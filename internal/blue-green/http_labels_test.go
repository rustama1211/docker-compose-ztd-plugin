package bluegreen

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

func TestSwitchTrafficAppliesFullHTTPLabels(t *testing.T) {
	t.Parallel()

	store := state.NewStore(t.TempDir())
	if err := store.Save("project", state.DeploymentState{
		Service:   "api",
		Strategy:  state.StrategyBlueGreen,
		Blue:      []string{"blue-id"},
		Green:     []string{"green-id"},
		Active:    state.ColorBlue,
		CreatedAt: time.Now().UTC(),
		QA:        &state.QAModes{Headers: "X-Env=green"},
	}); err != nil {
		t.Fatalf("save state: %v", err)
	}

	dynamicPath := t.TempDir() + "/dynamic.yml"
	deployer := NewDeployer(logrus.New(), nil, &dockerMock{
		labels: map[string]string{
			"traefik.http.routers.api.rule":                             "Host(`example.com`)",
			"traefik.http.routers.api.entryPoints":                      "websecure",
			"traefik.http.routers.api.middlewares":                      "auth",
			"traefik.http.routers.api.tls.certResolver":                 "le",
			"traefik.http.services.api.loadBalancer.server.port":        "8080",
			"traefik.http.services.api.loadBalancer.sticky.cookie.name": "sid",
			"traefik.http.middlewares.auth.basicAuth.users":             "user:hash",
		},
	}, store)

	if err := deployer.switchTraffic(context.Background(), Options{
		Service:           "api",
		SwitchTo:          state.ColorGreen,
		TraefikConfigFile: dynamicPath,
	}); err != nil {
		t.Fatalf("switch traffic failed: %v", err)
	}

	data, err := os.ReadFile(dynamicPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg types.DynamicConfig
	if err := configio.UnmarshalYAML(data, &cfg); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	for name, wantService := range map[string]string{"api": "api-green", "api-qa-headers": "api-green"} {
		r := cfg.HTTP.Routers[name]
		if r.Service != wantService || len(r.EntryPoints) != 1 || r.EntryPoints[0] != "websecure" ||
			len(r.Middlewares) != 1 || r.Middlewares[0] != "auth" || r.TLS == nil || r.TLS.CertResolver != "le" {
			t.Fatalf("router %q missing labels from containers: %#v\n%s", name, r, data)
		}
	}
	green := cfg.HTTP.Services["api-green"].LoadBalancer
	if green == nil || green.Sticky == nil || green.Sticky.Cookie.Name != "sid" {
		t.Fatalf("api-green missing sticky cookie:\n%s", data)
	}
	if _, ok := cfg.HTTP.Middlewares["auth"]; !ok {
		t.Fatalf("auth middleware missing:\n%s", data)
	}
}
