package traefik

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ku9nov/docker-compose-ztd-plugin/internal/state"
)

func TestExtractTCPRouterTLS(t *testing.T) {
	cases := []struct {
		name            string
		labels          map[string]string
		wantNil         bool
		wantPassthrough bool
		wantResolver    string
	}{
		{
			name:    "no tls labels",
			labels:  map[string]string{},
			wantNil: true,
		},
		{
			name:   "bare tls=true",
			labels: map[string]string{"traefik.tcp.routers.r.tls": "true"},
		},
		{
			name:    "bare tls=false",
			labels:  map[string]string{"traefik.tcp.routers.r.tls": "false"},
			wantNil: true,
		},
		{
			name: "passthrough without bare tls label",
			labels: map[string]string{
				"traefik.tcp.routers.r.tls.passthrough": "true",
			},
			wantPassthrough: true,
		},
		{
			name: "certresolver",
			labels: map[string]string{
				"traefik.tcp.routers.r.tls":              "true",
				"traefik.tcp.routers.r.tls.certresolver": "le",
			},
			wantResolver: "le",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractTCPRouterTLS(tc.labels, "r")
			if tc.wantNil {
				if got != nil {
					t.Fatalf("expected nil TLS, got %#v", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("expected TLS block, got nil")
			}
			if got.Passthrough != tc.wantPassthrough {
				t.Fatalf("passthrough: want %v, got %v", tc.wantPassthrough, got.Passthrough)
			}
			if got.CertResolver != tc.wantResolver {
				t.Fatalf("certResolver: want %q, got %q", tc.wantResolver, got.CertResolver)
			}
		})
	}
}

// Blue-green reads raw container labels; camelCase keys and full TCP TLS
// options must carry through just like in the rolling generator.
func TestApplyBlueGreenConfig_CarriesTCPTLSOptionsFromLabels(t *testing.T) {
	t.Parallel()

	routes := ExtractTCPRoutes(map[string]string{
		"traefik.tcp.routers.api-xmpp.rule":                       "HostSNI(`*`)",
		"traefik.tcp.routers.api-xmpp.entryPoints":                "xmpp",
		"traefik.tcp.routers.api-xmpp.middlewares":                "ip-allow",
		"traefik.tcp.routers.api-xmpp.tls.passthrough":            "true",
		"traefik.tcp.services.api-xmpp.loadBalancer.server.port":  "5222",
		"traefik.tcp.routers.api-plain.rule":                      "HostSNI(`*`)",
		"traefik.tcp.routers.api-plain.tls":                       "false",
		"traefik.tcp.services.api-plain.loadbalancer.server.port": "5223",
	})
	if len(routes) != 2 {
		t.Fatalf("expected 2 TCP routes, got %d", len(routes))
	}

	path := filepath.Join(t.TempDir(), "dynamic_conf.yml")
	err := ApplyBlueGreenConfig(path, BlueGreenConfigInput{
		Service:        "api",
		Active:         state.ColorBlue,
		ProductionRule: "Host(`example.com`)",
		Port:           "8080",
		BlueIDs:        []string{"aaaaaaaaaaaa111111111111"},
		GreenIDs:       []string{"bbbbbbbbbbbb222222222222"},
		TCPRouters:     routes,
		QA:             &state.QAModes{IP: "10.0.0.0/24"},
	})
	if err != nil {
		t.Fatalf("apply config: %v", err)
	}
	cfg, err := readDynamicConfig(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	for name, wantService := range map[string]string{
		"api-xmpp":               "api-xmpp-blue",
		"api-qa-api-xmpp-tcp-ip": "api-xmpp-green",
	} {
		r, ok := cfg.TCP.Routers[name]
		if !ok {
			t.Fatalf("missing TCP router %q", name)
		}
		if r.Service != wantService {
			t.Fatalf("%s: service want %q, got %q", name, wantService, r.Service)
		}
		if len(r.EntryPoints) != 1 || r.EntryPoints[0] != "xmpp" {
			t.Fatalf("%s: unexpected entrypoints %#v", name, r.EntryPoints)
		}
		if len(r.Middlewares) != 1 || r.Middlewares[0] != "ip-allow" {
			t.Fatalf("%s: unexpected middlewares %#v", name, r.Middlewares)
		}
		if r.TLS == nil || !r.TLS.Passthrough {
			t.Fatalf("%s: expected tls passthrough, got %#v", name, r.TLS)
		}
	}
	if plain := cfg.TCP.Routers["api-plain"]; plain.TLS != nil {
		t.Fatalf("api-plain: tls=false must not enable TLS, got %#v", plain.TLS)
	}
}

// Blue-green/canary rewrite the dynamic config in place. Sections they do not
// manage (middlewares, UDP, other services' load balancer options) must survive.
func TestApplyBlueGreenConfig_PreservesUnmanagedSections(t *testing.T) {
	t.Parallel()

	golden, err := os.ReadFile(filepath.Join("testdata", "dynamic_conf.golden.yml"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	path := filepath.Join(t.TempDir(), "dynamic_conf.yml")
	if err := os.WriteFile(path, golden, 0o644); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	err = ApplyBlueGreenConfig(path, BlueGreenConfigInput{
		Service:        "other",
		Active:         state.ColorBlue,
		ProductionRule: "Host(`other.example.com`)",
		Port:           "8080",
		BlueIDs:        []string{"aaaaaaaaaaaa111111111111"},
	})
	if err != nil {
		t.Fatalf("apply config: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	content := string(data)
	assertContains(t, content, "redirect-to-https:")
	assertContains(t, content, "sticky:")
	assertContains(t, content, "strategy: p2c")
	assertContains(t, content, "certResolver: letsencrypt")
	assertContains(t, content, "passthrough: true")
	assertContains(t, content, "udp:")
	assertContains(t, content, "example-dns:")
	assertContains(t, content, "other-blue:")
}
