package app

import (
	"slices"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
)

func TestMapSources(t *testing.T) {
	light, dark := config.DefaultMapStyleLight, config.DefaultMapStyleDark
	for _, tc := range []struct {
		name string
		m    config.MapSettings
		want []string
	}{
		{"off", config.MapSettings{LightStyleURL: light, DarkStyleURL: dark}, nil},
		{"default", config.MapSettings{Enabled: true, LightStyleURL: light, DarkStyleURL: dark}, []string{"https://tiles.openfreemap.org"}},
		{"own style", config.MapSettings{Enabled: true, LightStyleURL: "http://maps.example.com/style.json", DarkStyleURL: dark}, []string{"http:", "https://tiles.openfreemap.org"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mapSources(tc.m); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
