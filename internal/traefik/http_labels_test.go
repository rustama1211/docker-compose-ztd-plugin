package traefik

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ku9nov/docker-compose-ztd-plugin/internal/state"
	"github.com/ku9nov/docker-compose-ztd-plugin/internal/types"
)

// fullHTTPLabels mixes camelCase and lowercase keys on purpose: label keys
// are case-insensitive in every strategy.
func fullHTTPLabels() map[string]string {
	return map[string]string{
		"traefik.http.routers.api.rule":                                           "Host(`example.com`)",
		"traefik.http.routers.api.entryPoints":                                    "websecure",
		"traefik.http.routers.api.middlewares":                                    "auth",
		"traefik.http.routers.api.ruleSyntax":                                     "v3",
		"traefik.http.routers.api.tls.certResolver":                               "le",
		"traefik.http.routers.api.tls.domains[0].main":                            "example.com",
		"traefik.http.routers.catchall.rule":                                      "HostRegexp(`.+`)",
		"traefik.http.routers.catchall.priority":                                  "1",
		"traefik.http.routers.catchall.entrypoints":                               "web",
		"traefik.http.routers.dashboard.rule":                                     "Host(`traefik.example.com`)",
		"traefik.http.routers.dashboard.service":                                  "api@internal",
		"traefik.http.services.api.loadBalancer.server.port":                      "8443",
		"traefik.http.services.api.loadBalancer.server.scheme":                    "https",
		"traefik.http.services.api.loadBalancer.server.weight":                    "3",
		"traefik.http.services.api.loadBalancer.strategy":                         "p2c",
		"traefik.http.services.api.loadBalancer.serversTransport":                 "insecure",
		"traefik.http.services.api.loadBalancer.passHostHeader":                   "false",
		"traefik.http.services.api.loadBalancer.responseForwarding.flushInterval": "100ms",
		"traefik.http.services.api.loadbalancer.healthcheck.path":                 "/health",
		"traefik.http.services.api.loadBalancer.sticky.cookie.name":               "sid",
		"traefik.http.services.api.loadBalancer.sticky.cookie.secure":             "true",
		"traefik.http.middlewares.auth.basicAuth.users":                           "user:hash",
	}
}

const (
	blueID  = "aaaaaaaaaaaa111111111111"
	greenID = "bbbbbbbbbbbb222222222222"
)

func assertFullLoadBalancer(t *testing.T, cfg types.DynamicConfig, name string, host string) {
	t.Helper()
	svc, ok := cfg.HTTP.Services[name]
	if !ok || svc.LoadBalancer == nil {
		t.Fatalf("missing load balancer service %q", name)
	}
	lb := svc.LoadBalancer
	if len(lb.Servers) != 1 || lb.Servers[0].URL != "https://"+host+":8443" {
		t.Fatalf("%s: unexpected servers %#v", name, lb.Servers)
	}
	if lb.Servers[0].Weight == nil || *lb.Servers[0].Weight != 3 {
		t.Fatalf("%s: expected server weight 3", name)
	}
	if lb.Strategy != "p2c" || lb.ServersTransport != "insecure" {
		t.Fatalf("%s: strategy/serversTransport not applied: %#v", name, lb)
	}
	if lb.PassHostHeader == nil || *lb.PassHostHeader {
		t.Fatalf("%s: expected passHostHeader=false", name)
	}
	if lb.ResponseForwarding == nil || lb.ResponseForwarding.FlushInterval != "100ms" {
		t.Fatalf("%s: responseForwarding not applied", name)
	}
	if lb.HealthCheck == nil || lb.HealthCheck.Path != "/health" {
		t.Fatalf("%s: lowercase healthcheck label not applied", name)
	}
	if lb.Sticky == nil || lb.Sticky.Cookie == nil || lb.Sticky.Cookie.Name != "sid" {
		t.Fatalf("%s: sticky cookie not applied", name)
	}
}

func assertRouter(t *testing.T, cfg types.DynamicConfig, name string, want types.HTTPRouter) {
	t.Helper()
	got, ok := cfg.HTTP.Routers[name]
	if !ok {
		t.Fatalf("missing HTTP router %q; routers: %v", name, routerKeys(cfg))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("router %q:\n got  %#v\n want %#v", name, got, want)
	}
}

func routerKeys(cfg types.DynamicConfig) []string {
	keys := []string{}
	for k := range cfg.HTTP.Routers {
		keys = append(keys, k)
	}
	return keys
}

func TestApplyBlueGreenConfig_FullHTTPLabels(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "dynamic_conf.yml")
	http := ExtractHTTPRoutes(fullHTTPLabels(), "api")
	err := ApplyBlueGreenConfig(path, BlueGreenConfigInput{
		Service:  "api",
		Active:   state.ColorBlue,
		BlueIDs:  []string{blueID},
		GreenIDs: []string{greenID},
		HTTP:     http,
		QA:       &state.QAModes{Host: "green.example.com", Headers: "X-Env=green"},
	})
	if err != nil {
		t.Fatalf("apply config: %v", err)
	}
	cfg, err := readDynamicConfig(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}

	assertFullLoadBalancer(t, cfg, "api-blue", "aaaaaaaaaaaa")
	assertFullLoadBalancer(t, cfg, "api-green", "bbbbbbbbbbbb")
	if _, ok := cfg.HTTP.Services["api"]; ok {
		t.Fatalf("plain api service must be replaced by api-blue/api-green")
	}

	apiTLS := &types.RouterTLS{CertResolver: "le", Domains: []types.TLSDomain{{Main: "example.com"}}}
	assertRouter(t, cfg, "api", types.HTTPRouter{
		Rule: "Host(`example.com`)", Service: "api-blue", EntryPoints: []string{"websecure"},
		Middlewares: []string{"auth"}, RuleSyntax: "v3", TLS: apiTLS,
	})
	assertRouter(t, cfg, "catchall", types.HTTPRouter{
		Rule: "HostRegexp(`.+`)", Service: "api-blue", EntryPoints: []string{"web"}, Priority: 1,
	})
	assertRouter(t, cfg, "dashboard", types.HTTPRouter{
		Rule: "Host(`traefik.example.com`)", Service: "api@internal",
	})

	// QA routers inherit the production router's options and point to green.
	assertRouter(t, cfg, "api-qa-headers", types.HTTPRouter{
		Rule: "Host(`example.com`) && Header(`X-Env`, `green`)", Service: "api-green",
		EntryPoints: []string{"websecure"}, Middlewares: []string{"auth"}, RuleSyntax: "v3",
		Priority: qaRouterPriority, TLS: apiTLS,
	})
	assertRouter(t, cfg, "api-qa-host", types.HTTPRouter{
		Rule: "Host(`green.example.com`)", Service: "api-green",
		EntryPoints: []string{"websecure"}, Middlewares: []string{"auth"}, RuleSyntax: "v3",
		Priority: qaRouterPriority, TLS: &types.RouterTLS{CertResolver: "le"},
	})
	assertRouter(t, cfg, "api-qa-catchall-headers", types.HTTPRouter{
		Rule: "HostRegexp(`.+`) && Header(`X-Env`, `green`)", Service: "api-green",
		EntryPoints: []string{"web"}, Priority: qaRouterPriority,
	})
	if _, ok := cfg.HTTP.Routers["api-qa-dashboard-headers"]; ok {
		t.Fatalf("routers that do not target the service must not get QA routers")
	}
	if _, ok := cfg.HTTP.Middlewares["auth"]; !ok {
		t.Fatalf("expected auth middleware from labels")
	}

	// Switch to green and drop QA modes: production routers follow, and no
	// QA router from the previous run is left behind.
	err = ApplyBlueGreenConfig(path, BlueGreenConfigInput{
		Service:  "api",
		Active:   state.ColorGreen,
		BlueIDs:  []string{blueID},
		GreenIDs: []string{greenID},
		HTTP:     http,
	})
	if err != nil {
		t.Fatalf("apply switch: %v", err)
	}
	cfg, err = readDynamicConfig(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if cfg.HTTP.Routers["api"].Service != "api-green" || cfg.HTTP.Routers["catchall"].Service != "api-green" {
		t.Fatalf("production routers did not switch to green: %v", cfg.HTTP.Routers)
	}
	for name := range cfg.HTTP.Routers {
		if strings.HasPrefix(name, "api-qa-") {
			t.Fatalf("stale QA router %q left after QA modes were removed", name)
		}
	}
}

func TestApplyBlueGreenConfig_QARulesFollowRouterSyntaxAndPriority(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "dynamic_conf.yml")
	err := ApplyBlueGreenConfig(path, BlueGreenConfigInput{
		Service:  "api",
		Active:   state.ColorBlue,
		BlueIDs:  []string{blueID},
		GreenIDs: []string{greenID},
		HTTP: ExtractHTTPRoutes(map[string]string{
			"traefik.http.routers.api.rule":       "Host(`a.com`) || Host(`b.com`)",
			"traefik.http.routers.api.rulesyntax": "v2",
			"traefik.http.routers.api.priority":   "500",
		}, "api"),
		QA: &state.QAModes{Headers: "X-Env=green", Cookies: "env=green"},
	})
	if err != nil {
		t.Fatalf("apply config: %v", err)
	}
	cfg, err := readDynamicConfig(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	headers := cfg.HTTP.Routers["api-qa-headers"]
	if headers.Rule != "(Host(`a.com`) || Host(`b.com`)) && Headers(`X-Env`, `green`)" {
		t.Fatalf("unexpected v2 header QA rule: %s", headers.Rule)
	}
	if headers.Priority != 501 {
		t.Fatalf("QA router must outrank its production router (500), got %d", headers.Priority)
	}
	if cookies := cfg.HTTP.Routers["api-qa-cookies"]; !strings.Contains(cookies.Rule, "HeadersRegexp(`Cookie`") {
		t.Fatalf("unexpected v2 cookie QA rule: %s", cookies.Rule)
	}
}

func TestApplyCanaryConfig_FullHTTPLabels(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "dynamic_conf.yml")
	err := ApplyCanaryConfig(path, CanaryConfigInput{
		Service:   "api",
		OldIDs:    []string{blueID},
		NewIDs:    []string{greenID},
		NewWeight: 10,
		HTTP:      ExtractHTTPRoutes(fullHTTPLabels(), "api"),
	})
	if err != nil {
		t.Fatalf("apply config: %v", err)
	}
	cfg, err := readDynamicConfig(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}

	assertFullLoadBalancer(t, cfg, "api_old", "aaaaaaaaaaaa")
	assertFullLoadBalancer(t, cfg, "api_new", "bbbbbbbbbbbb")

	weighted := cfg.HTTP.Services["api"].Weighted
	if weighted == nil {
		t.Fatalf("expected weighted api service")
	}
	wantServices := []types.HTTPWeightedService{{Name: "api_old", Weight: 90}, {Name: "api_new", Weight: 10}}
	if !reflect.DeepEqual(weighted.Services, wantServices) {
		t.Fatalf("unexpected weighted services %#v", weighted.Services)
	}
	if weighted.Sticky == nil || weighted.Sticky.Cookie == nil || weighted.Sticky.Cookie.Name != "sid_canary" ||
		weighted.Sticky.Cookie.Secure == nil || !*weighted.Sticky.Cookie.Secure {
		t.Fatalf("expected sticky cookie sid_canary on weighted service, got %#v", weighted.Sticky)
	}

	assertRouter(t, cfg, "api", types.HTTPRouter{
		Rule: "Host(`example.com`)", Service: "api", EntryPoints: []string{"websecure"},
		Middlewares: []string{"auth"}, RuleSyntax: "v3",
		TLS: &types.RouterTLS{CertResolver: "le", Domains: []types.TLSDomain{{Main: "example.com"}}},
	})
	assertRouter(t, cfg, "catchall", types.HTTPRouter{
		Rule: "HostRegexp(`.+`)", Service: "api", EntryPoints: []string{"web"}, Priority: 1,
	})
	assertRouter(t, cfg, "dashboard", types.HTTPRouter{
		Rule: "Host(`traefik.example.com`)", Service: "api@internal",
	})
	if _, ok := cfg.HTTP.Middlewares["auth"]; !ok {
		t.Fatalf("expected auth middleware from labels")
	}
}

// Without any HTTP router for the service, both strategies keep the previous
// behaviour: a router named after the service with Host(`<service>.local`).
func TestApplyStrategies_FallbackRouterWhenNoneTargetsService(t *testing.T) {
	t.Parallel()

	labels := map[string]string{"traefik.http.services.api.loadbalancer.server.port": "8080"}

	bgPath := filepath.Join(t.TempDir(), "bg.yml")
	if err := ApplyBlueGreenConfig(bgPath, BlueGreenConfigInput{
		Service: "api", Active: state.ColorBlue, BlueIDs: []string{blueID},
		HTTP: ExtractHTTPRoutes(labels, "api"),
	}); err != nil {
		t.Fatalf("apply blue-green: %v", err)
	}
	bg, err := readDynamicConfig(bgPath)
	if err != nil {
		t.Fatalf("read blue-green config: %v", err)
	}
	assertRouter(t, bg, "api", types.HTTPRouter{Rule: "Host(`api.local`)", Service: "api-blue"})

	canaryPath := filepath.Join(t.TempDir(), "canary.yml")
	if err := ApplyCanaryConfig(canaryPath, CanaryConfigInput{
		Service: "api", OldIDs: []string{blueID}, NewIDs: []string{greenID}, NewWeight: 10,
		HTTP: ExtractHTTPRoutes(labels, "api"),
	}); err != nil {
		t.Fatalf("apply canary: %v", err)
	}
	canary, err := readDynamicConfig(canaryPath)
	if err != nil {
		t.Fatalf("read canary config: %v", err)
	}
	assertRouter(t, canary, "api", types.HTTPRouter{Rule: "Host(`api.local`)", Service: "api"})
	if canary.HTTP.Services["api"].Weighted.Sticky != nil {
		t.Fatalf("weighted sticky must stay off without sticky labels")
	}
	if got := canary.HTTP.Services["api_old"].LoadBalancer.Servers[0].URL; got != "http://aaaaaaaaaaaa:8080" {
		t.Fatalf("unexpected server URL %s", got)
	}
}
