package model

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/ansisvg"
	"github.com/muesli/termenv"
)

// captureTitle is the README picture's accessible name; cli/README.md uses
// the same words as the image's alt text.
const captureTitle = "Terminal dashboard showing request, status code and route cards with synthetic data"

// capturePath is the README picture, kept outside docs/ so the root README
// can use it too.
var capturePath = filepath.Join("..", "..", "..", "assets", "screenshots", "cli-dashboard.svg")

// TestREADMECapture draws the dashboard view with the synthetic fixtures at
// 120 columns in true colour and checks it against the README picture. When
// the view changes, redraw the picture with scripts/capture.sh and review it
// by eye before committing it.
func TestREADMECapture(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })

	m := loadedModel(t, 120, 40)
	got := ansisvg.Render(m.View(), ansisvg.Options{Title: captureTitle, Cols: 120})

	if *update {
		if err := os.MkdirAll(filepath.Dir(capturePath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(capturePath, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("README picture missing (run scripts/capture.sh and review it): %v", err)
	}
	if got != string(want) {
		t.Errorf("the dashboard no longer matches %s; run scripts/capture.sh and review the new picture", capturePath)
	}
}
