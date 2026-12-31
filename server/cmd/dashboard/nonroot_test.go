package main

// TestNonRootWritableState runs this command, as built into the test
// binary, as an unprivileged user in a disposable container, the way the
// image runs it. TestStateDirsApartInLayouts checks that the deployment
// layouts keep the agent's checkpoint directory apart from the dashboard's
// state directory.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

func TestMain(m *testing.M) {
	if storetest.Role() == "dashboard" {
		os.Exit(run())
	}
	os.Exit(m.Run())
}

// TestNonRootWritableState starts the dashboard as UID 65532 with only its
// data directory writable and the Traefik log directory mounted read-only.
// It must become ready, write its v4 state, and take one write through
// the API: creating the first administrator.
func TestNonRootWritableState(t *testing.T) {
	logs := t.TempDir()
	if err := os.WriteFile(filepath.Join(logs, "access.log"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := storetest.StartHelper(t, storetest.Helper{
		Role: "dashboard",
		RunArgs: []string{
			"--tmpfs", "/data:rw,mode=0700,uid=65532,gid=65532",
			"-v", logs + ":/logs:ro",
			"-p", "127.0.0.1::3000",
			"-e", "DATA_DIR=/data", "-e", "PORT=3000", "-e", "DASHBOARD_WEB_DIR=/nonexistent",
			"-e", "DASHBOARD_UPDATE_CHECKS=off", // no test reaches GitHub
		},
	})
	base := "http://" + c.Port(t, "3000/tcp") + "/api/v1"
	var ready bool
	for range 60 {
		resp, err := http.Get(base + "/health/ready")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("dashboard did not become ready:\n%s", c.Logs())
	}

	state := "/data/v4/dashboard"
	owners := c.Exec(t, "", "stat", "-c", "%u:%g %n", state, path.Join(state, sqlite.FileName), path.Join(state, identity.TokenFileName))
	for line := range strings.Lines(owners) {
		if !strings.HasPrefix(line, storetest.UnprivilegedUser+" ") {
			t.Errorf("state file not owned by %s: %s", storetest.UnprivilegedUser, strings.TrimSpace(line))
		}
	}
	if out, err := storetest.DockerErr("exec", "--user", storetest.UnprivilegedUser, c.ID, "touch", "/logs/probe"); err == nil {
		t.Fatalf("the log mount is writable: %s", out)
	}

	token := strings.TrimSpace(c.Exec(t, "", "cat", path.Join(state, identity.TokenFileName)))
	body, err := json.Marshal(map[string]string{"setupToken": token, "username": "admin", "password": "correct horse battery staple"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(base+"/setup", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup = %d %s\n%s", resp.StatusCode, reply, c.Logs())
	}
	resp, err = http.Get(base + "/setup")
	if err != nil {
		t.Fatal(err)
	}
	reply, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(reply), `"required":false`) {
		t.Fatalf("setup status after the write = %s", reply)
	}
	c.Stop(t, 10*time.Second)
	if out := c.Logs(); !strings.Contains(out, "store opened") {
		t.Fatalf("no store opened line in the log:\n%s", out)
	}
}

// storage names where a container path lives: the volume, claim or host
// directory under its mount, and the path inside it.
type storage struct {
	source, rel string
}

func (a storage) overlaps(b storage) bool {
	if a.source != b.source {
		return false
	}
	return a.rel == b.rel || strings.HasPrefix(a.rel+"/", b.rel+"/") || strings.HasPrefix(b.rel+"/", a.rel+"/")
}

type mount struct{ source, target string }

// resolve finds the mount that holds p.
func resolve(t *testing.T, p string, mounts []mount) storage {
	t.Helper()
	best := -1
	for i, mt := range mounts {
		if (p == mt.target || strings.HasPrefix(p, strings.TrimSuffix(mt.target, "/")+"/")) &&
			(best < 0 || len(mt.target) > len(mounts[best].target)) {
			best = i
		}
	}
	if best < 0 {
		t.Fatalf("%s is on no mount: it would be lost with the container", p)
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(p, mounts[best].target), "/")
	return storage{source: mounts[best].source, rel: rel}
}

// dashboardStateDir is where the dashboard keeps v4 state with env.
func dashboardStateDir(t *testing.T, env map[string]string) string {
	t.Helper()
	cfg, err := config.Load(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatalf("dashboard settings: %v", err)
	}
	return cfg.StateDir()
}

// agentStateDir is where the agent keeps its checkpoints with env, as
// agent/internal/config resolves it.
func agentStateDir(env map[string]string) string {
	if v := env["TRAEFIK_LOG_DASHBOARD_STATE_DIR"]; v != "" {
		return v
	}
	pos := env["POSITION_FILE"]
	if pos == "" {
		pos = "/data/.position"
	}
	return path.Join(path.Dir(pos), "v4", "agent")
}

func readYAML(t *testing.T, file string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var docs []map[string]any
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return docs
		}
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if doc != nil {
			docs = append(docs, doc)
		}
	}
}

// composeVar matches Compose interpolation: ${NAME}, ${NAME:-default},
// ${NAME-default}, ${NAME:?message} and ${NAME?message}.
var composeVar = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-?])([^}]*))?\}`)

// composeExpand interpolates s as docker compose does with none of the
// variables set: a default is used, and a required variable gets a
// placeholder, as a user's value would stand there.
func composeExpand(s string) string {
	return composeVar.ReplaceAllStringFunc(s, func(m string) string {
		g := composeVar.FindStringSubmatch(m)
		switch {
		case strings.HasSuffix(g[2], "-"):
			return g[3]
		case strings.HasSuffix(g[2], "?"):
			return "placeholder"
		}
		return ""
	})
}

func obj(v any) map[string]any { x, _ := v.(map[string]any); return x }
func arr(v any) []any          { x, _ := v.([]any); return x }
func str(v any) string         { x, _ := v.(string); return x }

func checkApart(t *testing.T, denv map[string]string, dm []mount, aenv map[string]string, am []mount) {
	t.Helper()
	d := resolve(t, dashboardStateDir(t, denv), dm)
	a := resolve(t, agentStateDir(aenv), am)
	t.Logf("dashboard state at %s %q, agent checkpoints at %s %q", d.source, d.rel, a.source, a.rel)
	if d.overlaps(a) {
		t.Fatalf("dashboard state %+v and agent checkpoints %+v share storage", d, a)
	}
}

// TestStateDirsApartInLayouts reads the Compose file and the Kubernetes
// manifests: the dashboard's state directory and the agent's checkpoint
// directory must resolve to different storage, or apart within one.
func TestStateDirsApartInLayouts(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	t.Run("Compose", func(t *testing.T) {
		services := obj(readYAML(t, filepath.Join(root, "docker-compose.yml"))[0]["services"])
		layout := func(name string) (map[string]string, []mount) {
			svc := obj(services[name])
			if svc == nil {
				t.Fatalf("docker-compose.yml has no service %s", name)
			}
			env := map[string]string{}
			switch e := svc["environment"].(type) {
			case []any:
				for _, kv := range e {
					k, v, _ := strings.Cut(composeExpand(str(kv)), "=")
					env[k] = v
				}
			case map[string]any:
				for k, v := range e {
					env[k] = composeExpand(str(v))
				}
			}
			var mounts []mount
			for _, v := range arr(svc["volumes"]) {
				parts := strings.Split(composeExpand(str(v)), ":")
				if len(parts) < 2 {
					t.Fatalf("volume %q of %s", str(v), name)
				}
				src := "volume:" + parts[0]
				if strings.HasPrefix(parts[0], ".") || strings.HasPrefix(parts[0], "/") {
					src = "bind:" + path.Clean(parts[0])
				}
				mounts = append(mounts, mount{source: src, target: parts[1]})
			}
			return env, mounts
		}
		denv, dm := layout("traefik-dashboard")
		aenv, am := layout("traefik-agent")
		checkApart(t, denv, dm, aenv, am)
	})
	t.Run("Kubernetes", func(t *testing.T) {
		configMaps := map[string]map[string]string{}
		var workloads []map[string]any
		files, err := filepath.Glob(filepath.Join(root, "k8s", "*.yaml"))
		if err != nil || len(files) == 0 {
			t.Fatalf("k8s manifests: %v %v", files, err)
		}
		for _, f := range files {
			for _, doc := range readYAML(t, f) {
				switch str(doc["kind"]) {
				case "ConfigMap":
					data := map[string]string{}
					for k, v := range obj(doc["data"]) {
						data[k] = str(v)
					}
					configMaps[str(obj(doc["metadata"])["name"])] = data
				case "Deployment", "StatefulSet", "DaemonSet":
					workloads = append(workloads, doc)
				}
			}
		}
		layout := func(container string) (map[string]string, []mount) {
			for _, w := range workloads {
				spec := obj(obj(obj(w["spec"])["template"])["spec"])
				volumes := map[string]string{}
				for _, v := range arr(spec["volumes"]) {
					v := obj(v)
					switch {
					case obj(v["persistentVolumeClaim"]) != nil:
						volumes[str(v["name"])] = "pvc:" + str(obj(v["persistentVolumeClaim"])["claimName"])
					case obj(v["hostPath"]) != nil:
						volumes[str(v["name"])] = "host:" + path.Clean(str(obj(v["hostPath"])["path"]))
					default:
						volumes[str(v["name"])] = "pod:" + str(obj(w["metadata"])["name"]) + "/" + str(v["name"])
					}
				}
				for _, c := range arr(spec["containers"]) {
					c := obj(c)
					if str(c["name"]) != container {
						continue
					}
					env := map[string]string{}
					for _, from := range arr(c["envFrom"]) {
						for k, v := range configMaps[str(obj(obj(from)["configMapRef"])["name"])] {
							env[k] = v
						}
					}
					for _, e := range arr(c["env"]) {
						if v, ok := obj(e)["value"]; ok {
							env[str(obj(e)["name"])] = str(v)
						}
					}
					var mounts []mount
					for _, vm := range arr(c["volumeMounts"]) {
						vm := obj(vm)
						mounts = append(mounts, mount{source: volumes[str(vm["name"])], target: str(vm["mountPath"])})
					}
					return env, mounts
				}
			}
			t.Fatalf("no container %s in k8s/", container)
			return nil, nil
		}
		denv, dm := layout("dashboard")
		aenv, am := layout("agent")
		checkApart(t, denv, dm, aenv, am)
	})
}
