package canary

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/ku9nov/docker-compose-ztd-plugin/internal/configio"
	"github.com/ku9nov/docker-compose-ztd-plugin/internal/state"
	"github.com/ku9nov/docker-compose-ztd-plugin/internal/types"
)

func TestRollbackAppliesFullHTTPLabels(t *testing.T) {
	t.Parallel()

	store := state.NewStore(t.TempDir())
	if err := store.Save("project", state.DeploymentState{
		Service:   "api",
		Strategy:  state.StrategyCanary,
		Old:       []string{"old-id"},
		New:       []string{"new-id"},
		Weight:    30,
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("save state: %v", err)
	}

	dynamicPath := t.TempDir() + "/dynamic.yml"
	deployer := NewDeployer(logrus.New(), nil, &dockerMock{
		labels: map[string]string{
			"traefik.http.routers.web.rule":                             "Host(`example.com`)",
			"traefik.http.routers.web.entryPoints":                      "websecure",
			"traefik.http.routers.web.tls.certResolver":                 "le",
			"traefik.http.services.api.loadBalancer.server.port":        "8080",
			"traefik.http.services.api.loadBalancer.strategy":           "p2c",
			"traefik.http.services.api.loadBalancer.sticky.cookie.name": "sid",
		},
	}, store)

	if err := deployer.rollback(context.Background(), Options{
		Service:           "api",
		TraefikConfigFile: dynamicPath,
	}); err != nil {
		t.Fatalf("rollback failed: %v", err)
	}

	data, err := os.ReadFile(dynamicPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg types.DynamicConfig
	if err := configio.UnmarshalYAML(data, &cfg); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	// Router with an arbitrary name keeps all its options and targets the
	// weighted service; no fallback router is added next to it.
	r := cfg.HTTP.Routers["web"]
	if r.Service != "api" || len(r.EntryPoints) != 1 || r.EntryPoints[0] != "websecure" || r.TLS == nil || r.TLS.CertResolver != "le" {
		t.Fatalf("router web missing labels from containers: %#v\n%s", r, data)
	}
	if _, ok := cfg.HTTP.Routers["api"]; ok {
		t.Fatalf("unexpected fallback router api:\n%s", data)
	}
	old := cfg.HTTP.Services["api_old"].LoadBalancer
	if old == nil || old.Strategy != "p2c" || old.Sticky == nil || old.Sticky.Cookie.Name != "sid" {
		t.Fatalf("api_old missing load balancer options:\n%s", data)
	}
	weighted := cfg.HTTP.Services["api"].Weighted
	if weighted == nil || len(weighted.Services) != 1 || weighted.Services[0].Name != "api_old" || weighted.Services[0].Weight != 100 {
		t.Fatalf("rollback must route 100%% to api_old:\n%s", data)
	}
}
