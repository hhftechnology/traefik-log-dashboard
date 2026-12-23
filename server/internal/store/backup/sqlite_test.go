package backup_test

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/backup"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

// dataVar names the data directory the writer role uses.
const dataVar = "TLD_TEST_DATA"

func TestMain(m *testing.M) {
	if storetest.Role() == "writer" {
		os.Exit(writer())
	}
	os.Exit(m.Run())
}

// writer appends history rows until it is killed, printing the number of
// each row once its transaction has committed.
func writer() int {
	ctx := context.Background()
	st, err := statedir.Open(ctx, stateOptions(os.Getenv(dataVar)))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	out := bufio.NewWriter(os.Stdout)
	for i := 1; ; i++ {
		if _, err := s.DeliveryHistory().Append(ctx, store.Delivery{Status: store.DeliverySuccess, Payload: strconv.Itoa(i)}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		_, _ = fmt.Fprintf(out, "committed %d\n", i)
		_ = out.Flush()
	}
}

func backupFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "dashboard-backup.db")
}

// openCopy opens a backup file as a store in a state directory of its own
// that has the same install ID, the way a restored database is opened.
func openCopy(t *testing.T, file, installID string) *sqlite.Store {
	t.Helper()
	dir := t.TempDir()
	data, err := os.ReadFile(file)
	ok(t, err)
	ok(t, os.WriteFile(filepath.Join(dir, sqlite.FileName), data, 0o600))
	s, err := sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: installID})
	if err != nil {
		t.Fatalf("open backup copy: %v", err)
	}
	return s
}

// TestBackupUnderLoadConsistent takes a backup while a writer appends
// history and renames a rule after each append. The copy must pass the
// integrity and foreign key checks, open as a store, answer every read,
// and be one snapshot: the rule's name says how many appends finished
// before it, so the history count is that number or one more.
func TestBackupUnderLoadConsistent(t *testing.T) {
	ctx := context.Background()
	st, _ := newState(t)
	s := openSQLite(t, st)
	defer closeStore(t, s)
	seed(t, s)
	rule := must[[]store.Rule](t)(s.AlertRules().List(ctx))[0]
	seeded := len(must[[]store.Delivery](t)(s.DeliveryHistory().List(ctx, store.HistoryQuery{Limit: 100000})))

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var written atomic.Int64
	var werr error
	wg.Go(func() {
		in := store.RuleInput{Name: rule.Name, Enabled: true, AgentID: rule.AgentID, DestinationIDs: rule.DestinationIDs,
			TriggerType: rule.TriggerType, Parameters: rule.Parameters}
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := s.DeliveryHistory().Append(ctx, store.Delivery{RuleID: rule.ID, Status: store.DeliverySuccess, Payload: "{}"}); err != nil {
				werr = err
				return
			}
			in.Name = fmt.Sprintf("n-%d", i)
			if _, err := s.AlertRules().Update(ctx, rule.ID, in); err != nil {
				werr = err
				return
			}
			written.Store(int64(i))
		}
	})
	for written.Load() < 50 {
		time.Sleep(5 * time.Millisecond)
	}
	out := backupFile(t)
	start := time.Now()
	h, err := backup.SQLite(ctx, st.Dir, out, nil)
	took := time.Since(start)
	n := written.Load()
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatalf("backup under load: %v", err)
	}
	if werr != nil {
		t.Fatalf("writer: %v", werr)
	}
	if after := written.Load(); after <= n {
		t.Logf("writer finished %d writes during the backup; the backup did not run beside writes", after-n)
	}
	t.Logf("backup of %d bytes took %s while %d writes had finished", h.Size, took, n)
	if h.Engine != backup.EngineSQLite || h.InstallID != st.Marker.InstallID || h.SchemaVersion < 1 {
		t.Fatalf("header = %+v", h)
	}
	if _, err := backup.Verify(ctx, out); err != nil {
		t.Fatalf("verify: %v", err)
	}

	c := openCopy(t, out, st.Marker.InstallID)
	defer closeStore(t, c)
	got := readAll(t, c)
	var k int
	if _, err := fmt.Sscanf(got.Rules[0].Name, "n-%d", &k); err != nil {
		t.Fatalf("rule name %q in the backup", got.Rules[0].Name)
	}
	if appended := len(got.History) - seeded; appended != k && appended != k+1 {
		t.Fatalf("backup holds %d appends and a rule renamed after %d: not one snapshot", appended, k)
	}
}

func TestVerifyRejectsModifiedFile(t *testing.T) {
	ctx := context.Background()
	st, _ := newState(t)
	s := openSQLite(t, st)
	seed(t, s)
	out := backupFile(t)
	h := must[backup.Header](t)(backup.SQLite(ctx, st.Dir, out, nil))
	closeStore(t, s)

	data, err := os.ReadFile(out)
	ok(t, err)
	data[len(data)/2] ^= 0xff
	ok(t, os.WriteFile(out, data, 0o600))
	if _, err := backup.Verify(ctx, out); !errors.Is(err, backup.ErrChecksum) {
		t.Fatalf("verify of a modified file = %v, want ErrChecksum", err)
	}
	if _, err := backup.SQLite(ctx, st.Dir, out, nil); !errors.Is(err, backup.ErrExists) {
		t.Fatalf("backup over an existing file = %v, want ErrExists", err)
	}
	ok(t, os.Remove(backup.SidecarPath(out)))
	if _, err := backup.Verify(ctx, out); !errors.Is(err, backup.ErrSidecar) {
		t.Fatalf("verify without a sidecar = %v, want ErrSidecar", err)
	}
	if strings.Contains(fmt.Sprint(h), st.Dir) {
		t.Fatalf("sidecar holds a host path: %+v", h)
	}
}

func TestRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, _ := newState(t)
	s := openSQLite(t, st)
	seed(t, s)
	want := readAll(t, s)
	out := backupFile(t)
	must[backup.Header](t)(backup.SQLite(ctx, st.Dir, out, nil))
	mutate(t, s)
	if got := readAll(t, s); got.Selection == want.Selection {
		t.Fatal("mutate changed nothing")
	}
	closeStore(t, s)

	res := must[backup.Result](t)(backup.RestoreSQLite(ctx, backup.RestoreOptions{State: st, In: out}))
	if res.Kept == "" || res.Adopted {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(st.Dir, res.Kept)); err != nil {
		t.Fatalf("replaced database not kept: %v", err)
	}
	s = openSQLite(t, st)
	defer closeStore(t, s)
	sameContents(t, readAll(t, s), want)
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("restored store not ready: %v", err)
	}
}

func TestRestoreRefusesLiveState(t *testing.T) {
	ctx := context.Background()
	st, _ := newState(t)
	s := openSQLite(t, st)
	seed(t, s)
	out := backupFile(t)
	must[backup.Header](t)(backup.SQLite(ctx, st.Dir, out, nil))
	closeStore(t, s)
	before := storetest.Manifest(t, st.Dir)

	release, err := statedir.HoldService(ctx, st, time.Second)
	ok(t, err)
	if _, err := backup.RestoreSQLite(ctx, backup.RestoreOptions{State: st, In: out}); !errors.Is(err, statedir.ErrInUse) {
		t.Fatalf("restore beside a running dashboard = %v, want ErrInUse", err)
	}
	storetest.SameManifest(t, before, storetest.Manifest(t, st.Dir), statedir.ServiceLockName)
	release()
	must[backup.Result](t)(backup.RestoreSQLite(ctx, backup.RestoreOptions{State: st, In: out}))
}

func TestRestoreRejectsNewerSchema(t *testing.T) {
	ctx := context.Background()
	st, _ := newState(t)
	s := openSQLite(t, st)
	seed(t, s)
	closeStore(t, s)
	known, err := sqlite.KnownVersion()
	ok(t, err)
	// A newer release's migration, as far as the version table shows.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(st.Dir, sqlite.FileName))
	ok(t, err)
	_, err = db.Exec(`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, 'future', '2027-01-01T00:00:00.000000Z')`, known+1)
	ok(t, errors.Join(err, db.Close()))
	out := backupFile(t)
	h := must[backup.Header](t)(backup.SQLite(ctx, st.Dir, out, nil))
	if h.SchemaVersion != known+1 {
		t.Fatalf("header version %d, want %d", h.SchemaVersion, known+1)
	}
	other, _ := newState(t)
	before := storetest.Manifest(t, other.Dir)
	if _, err := backup.RestoreSQLite(ctx, backup.RestoreOptions{State: other, In: out, AcceptOtherInstall: true}); !errors.Is(err, backup.ErrNewerSchema) {
		t.Fatalf("restore of a newer schema = %v, want ErrNewerSchema", err)
	}
	storetest.SameManifest(t, before, storetest.Manifest(t, other.Dir), statedir.ServiceLockName)
}

func TestRestoreOtherInstall(t *testing.T) {
	ctx := context.Background()
	st, _ := newState(t)
	s := openSQLite(t, st)
	seed(t, s)
	want := readAll(t, s)
	out := backupFile(t)
	must[backup.Header](t)(backup.SQLite(ctx, st.Dir, out, nil))
	closeStore(t, s)

	other, _ := newState(t)
	if _, err := backup.RestoreSQLite(ctx, backup.RestoreOptions{State: other, In: out}); !errors.Is(err, backup.ErrOtherInstall) {
		t.Fatalf("restore of another install's backup = %v, want ErrOtherInstall", err)
	}
	res := must[backup.Result](t)(backup.RestoreSQLite(ctx, backup.RestoreOptions{State: other, In: out, AcceptOtherInstall: true}))
	if !res.Adopted || res.Kept != "" {
		t.Fatalf("result = %+v", res)
	}
	s = openSQLite(t, other)
	defer closeStore(t, s)
	sameContents(t, readAll(t, s), want)
}

// TestBackupNeverTouchesV3 backs up and restores beside v3 data, with
// the backups kept under <data>/v4, and checks every v3 file is unchanged.
func TestBackupNeverTouchesV3(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	legacy := map[string]string{"dashboard.db": "v3 database", "dashboard.db-wal": "v3 wal", "dashboard.db-shm": "v3 shm", "alerts.json": "{}"}
	for name, body := range legacy {
		ok(t, os.WriteFile(filepath.Join(data, name), []byte(body), 0o600))
	}
	v3 := func() map[string]string {
		m := storetest.Manifest(t, data)
		for k := range m {
			if strings.HasPrefix(k, "v4"+string(filepath.Separator)) {
				delete(m, k)
			}
		}
		return m
	}
	before := v3()
	st := openState(t, data)
	if !st.LegacyDetected() {
		t.Fatal("v3 data not detected")
	}
	s := openSQLite(t, st)
	seed(t, s)
	backups := filepath.Join(data, "v4", "backups")
	ok(t, os.MkdirAll(backups, 0o700))
	out := filepath.Join(backups, "b.db")
	must[backup.Header](t)(backup.SQLite(ctx, st.Dir, out, nil))
	mutate(t, s)
	closeStore(t, s)
	must[backup.Result](t)(backup.RestoreSQLite(ctx, backup.RestoreOptions{State: st, In: out}))
	s = openSQLite(t, st)
	closeStore(t, s)
	storetest.SameManifest(t, before, v3())

	for _, p := range []string{filepath.Join(data, "b.db"), filepath.Join(data, "dashboard.db"), data} {
		if in, err := statedir.WithinLegacy(data, p); err != nil || !in {
			t.Errorf("WithinLegacy(%s) = %v, %v; want true", p, in, err)
		}
	}
	for _, p := range []string{out, backups, filepath.Join(t.TempDir(), "x.db")} {
		if in, err := statedir.WithinLegacy(data, p); err != nil || in {
			t.Errorf("WithinLegacy(%s) = %v, %v; want false", p, in, err)
		}
	}
}

// TestRecoveryAfterAbruptShutdown kills a writer process with SIGKILL in
// the middle of its writes. On the next open every row it reported
// committed is there, the database passes its integrity check and every
// read answers. A row written but not yet reported can also be there.
func TestRecoveryAfterAbruptShutdown(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	st := openState(t, data)
	s := openSQLite(t, st)
	seed(t, s)
	seeded := len(readAll(t, s).History)
	closeStore(t, s)

	cmd := exec.Command(os.Args[0], "-test.run=^$") //nolint:gosec // this test binary
	cmd.Env = append(os.Environ(), storetest.RoleVar+"=writer", dataVar+"="+data)
	stdout, err := cmd.StdoutPipe()
	ok(t, err)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	ok(t, cmd.Start())
	sc := bufio.NewScanner(stdout)
	last := 0
	for last < 200 && sc.Scan() {
		if _, err := fmt.Sscanf(sc.Text(), "committed %d", &last); err != nil {
			t.Fatalf("writer said %q", sc.Text())
		}
	}
	ok(t, cmd.Process.Signal(syscall.SIGKILL))
	_ = cmd.Wait()
	if last < 200 {
		t.Fatalf("writer stopped after %d rows: %s", last, stderr.String())
	}

	s = openSQLite(t, st)
	defer closeStore(t, s)
	got := readAll(t, s)
	rows := len(got.History) - seeded
	if rows < last {
		t.Fatalf("%d committed rows reported, %d found after restart", last, rows)
	}
	t.Logf("killed after %d reported commits; %d rows found (%d written but not yet reported)", last, rows, rows-last)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(st.Dir, sqlite.FileName)+"?mode=ro")
	ok(t, err)
	defer func() { _ = db.Close() }()
	var check string
	ok(t, db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&check))
	if check != "ok" {
		t.Fatalf("integrity_check after SIGKILL: %s", check)
	}
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("store after SIGKILL not ready: %v", err)
	}
}
