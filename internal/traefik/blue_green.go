package traefik

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ku9nov/docker-compose-ztd-plugin/internal/configio"
	"github.com/ku9nov/docker-compose-ztd-plugin/internal/state"
	"github.com/ku9nov/docker-compose-ztd-plugin/internal/types"
)

const qaRouterPriority = 100

type BlueGreenConfigInput struct {
	Service string
	Active  string
	// ProductionRule, Port and HealthCheck describe a single HTTP router and
	// are used only when HTTP is nil.
	ProductionRule string
	Port           string
	BlueIDs        []string
	GreenIDs       []string
	TCPRouters     []TCPRouteInput
	QA             *state.QAModes
	HealthCheck    *types.HealthChecks
	// HTTP is the full HTTP routing parsed from labels (see ExtractHTTPRoutes).
	HTTP *HTTPRouteInput
}

func ApplyBlueGreenConfig(path string, input BlueGreenConfigInput) error {
	if strings.TrimSpace(input.Service) == "" {
		return fmt.Errorf("service is required")
	}
	if input.Active != state.ColorBlue && input.Active != state.ColorGreen {
		return fmt.Errorf("active color must be blue or green")
	}
	if input.HTTP == nil && strings.TrimSpace(input.ProductionRule) == "" {
		return fmt.Errorf("production rule is required")
	}
	httpRoutes := resolveHTTPRoutes(input.HTTP, input.Service, input.ProductionRule, input.Port, input.HealthCheck)

	cfg, err := readDynamicConfig(path)
	if err != nil {
		return err
	}
	ensureHTTPConfig(&cfg)
	ensureTCPConfig(&cfg)

	blueService := serviceColorName(input.Service, state.ColorBlue)
	greenService := serviceColorName(input.Service, state.ColorGreen)

	// Production and QA routers written by earlier runs target the blue/green
	// services. Drop them first so renamed or removed routers and QA modes
	// do not linger; the current set is written below.
	deleteHTTPRoutersTargeting(cfg.HTTP.Routers, blueService, greenService)

	setOrDeleteHTTPService(cfg.HTTP.Services, blueService, input.BlueIDs, httpRoutes.Service)
	setOrDeleteHTTPService(cfg.HTTP.Services, greenService, input.GreenIDs, httpRoutes.Service)
	delete(cfg.HTTP.Services, input.Service)

	activeService := blueService
	if input.Active == state.ColorGreen {
		activeService = greenService
	}
	for _, name := range httpRoutes.routerNames() {
		router := httpRoutes.Routers[name]
		if router.Service != input.Service {
			// Router declared on this compose service but pointing elsewhere
			// (another service, api@internal, ...): write it unchanged.
			cfg.HTTP.Routers[name] = router
			continue
		}
		setHTTPQARouters(cfg.HTTP.Routers, input.Service, name, router, greenService, input.QA)
		router.Service = activeService
		cfg.HTTP.Routers[name] = router
	}
	mergeHTTPMiddlewares(cfg.HTTP, httpRoutes.Middlewares)

	for _, tcp := range input.TCPRouters {
		baseName := strings.TrimSpace(tcp.BackendBaseName)
		if baseName == "" {
			baseName = tcp.RouterService
		}
		blueTCPService := serviceColorName(baseName, state.ColorBlue)
		greenTCPService := serviceColorName(baseName, state.ColorGreen)
		setOrDeleteTCPService(cfg.TCP.Services, blueTCPService, input.BlueIDs, tcp.BackendPort)
		setOrDeleteTCPService(cfg.TCP.Services, greenTCPService, input.GreenIDs, tcp.BackendPort)
		delete(cfg.TCP.Services, tcp.RouterService)

		activeTCPService := blueTCPService
		if input.Active == state.ColorGreen {
			activeTCPService = greenTCPService
		}
		cfg.TCP.Routers[tcp.RouterName] = newTCPRouter(tcp.Rule, activeTCPService, tcp)

		setOrDeleteTCPQARouter(
			cfg.TCP.Routers,
			tcpQARouterName(input.Service, tcp.RouterName, "host"),
			tcpHostModeRule(input.QA),
			greenTCPService,
			tcp,
		)
		setOrDeleteTCPQARouter(
			cfg.TCP.Routers,
			tcpQARouterName(input.Service, tcp.RouterName, "ip"),
			appendRule(tcp.Rule, tcpIPModeExpr(input.QA)),
			greenTCPService,
			tcp,
		)
	}

	// Remove legacy single TCP QA routers from older versions.
	delete(cfg.TCP.Routers, qaRouterName(input.Service, "tcp-host"))
	delete(cfg.TCP.Routers, qaRouterName(input.Service, "tcp-ip"))

	pruneEmptyDynamicConfigSections(&cfg)

	data, err := configio.MarshalYAML(cfg)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return configio.WriteAtomic(path, data, 0o644)
}

func readDynamicConfig(path string) (types.DynamicConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return types.DynamicConfig{}, nil
		}
		return types.DynamicConfig{}, err
	}
	var cfg types.DynamicConfig
	if len(strings.TrimSpace(string(data))) == 0 {
		return cfg, nil
	}
	if err := configio.UnmarshalYAML(data, &cfg); err != nil {
		return types.DynamicConfig{}, err
	}
	return cfg, nil
}

func ensureHTTPConfig(cfg *types.DynamicConfig) {
	if cfg.HTTP == nil {
		cfg.HTTP = &types.HTTPConfig{}
	}
	if cfg.HTTP.Routers == nil {
		cfg.HTTP.Routers = map[string]types.HTTPRouter{}
	}
	if cfg.HTTP.Services == nil {
		cfg.HTTP.Services = map[string]types.HTTPService{}
	}
}

func ensureTCPConfig(cfg *types.DynamicConfig) {
	if cfg.TCP == nil {
		cfg.TCP = &types.TCPConfig{}
	}
	if cfg.TCP.Routers == nil {
		cfg.TCP.Routers = map[string]types.TCPRouter{}
	}
	if cfg.TCP.Services == nil {
		cfg.TCP.Services = map[string]types.TCPService{}
	}
}

func setOrDeleteHTTPService(services map[string]types.HTTPService, name string, ids []string, tpl HTTPServiceTemplate) {
	if len(ids) == 0 {
		delete(services, name)
		return
	}
	endpoints := make([]string, 0, len(ids))
	for _, id := range ids {
		endpoints = append(endpoints, shortID(id))
	}
	services[name] = types.HTTPService{LoadBalancer: tpl.loadBalancer(endpoints)}
}

func setOrDeleteWeightedHTTPService(services map[string]types.HTTPService, name string, weighted []types.HTTPWeightedService, sticky *types.Sticky) {
	if len(weighted) == 0 {
		delete(services, name)
		return
	}
	services[name] = types.HTTPService{
		Weighted: &types.HTTPWeightedRoute{
			Services: weighted,
			Sticky:   sticky,
		},
	}
}

func deleteHTTPRoutersTargeting(routers map[string]types.HTTPRouter, services ...string) {
	for name, router := range routers {
		for _, svc := range services {
			if router.Service == svc {
				delete(routers, name)
				break
			}
		}
	}
}

func setOrDeleteTCPService(services map[string]types.TCPService, name string, ids []string, port string) {
	if len(ids) == 0 {
		delete(services, name)
		return
	}
	servers := make([]types.TCPServer, 0, len(ids))
	for _, id := range ids {
		servers = append(servers, types.TCPServer{
			Address: shortID(id) + ":" + port,
		})
	}
	services[name] = types.TCPService{
		LoadBalancer: &types.TCPLoadBalancer{
			Servers: servers,
		},
	}
}

func setOrDeleteWeightedTCPService(services map[string]types.TCPService, name string, weighted []types.TCPWeightedService) {
	if len(weighted) == 0 {
		delete(services, name)
		return
	}
	services[name] = types.TCPService{
		Weighted: &types.TCPWeightedRoute{
			Services: weighted,
		},
	}
}

// setHTTPQARouters writes one QA router per enabled QA mode for the
// production router src, sending matching requests to target (green).
// QA routers inherit entrypoints, middlewares, TLS and ruleSyntax from src.
func setHTTPQARouters(routers map[string]types.HTTPRouter, service string, routerName string, src types.HTTPRouter, target string, qa *state.QAModes) {
	modes := []struct {
		mode string
		rule string
	}{
		{"host", hostModeRule(qa)},
		{"headers", appendRule(src.Rule, headerModeExpr(qa, src.RuleSyntax))},
		{"cookies", appendRule(src.Rule, cookieModeExpr(qa, src.RuleSyntax))},
		{"ip", appendRule(src.Rule, ipModeExpr(qa))},
	}
	for _, m := range modes {
		name := httpQARouterName(service, routerName, m.mode)
		if strings.TrimSpace(m.rule) == "" {
			delete(routers, name)
			continue
		}
		routers[name] = qaRouterFrom(src, m.rule, target, m.mode == "host")
	}
}

func qaRouterFrom(src types.HTTPRouter, rule string, service string, hostMode bool) types.HTTPRouter {
	router := src
	router.Rule = rule
	router.Service = service
	router.Priority = qaPriority(src)
	if src.TLS != nil {
		tls := *src.TLS
		if hostMode {
			// The QA host differs from production, so the production
			// certificate domains do not apply; let Traefik derive them
			// from the rule.
			tls.Domains = nil
		}
		router.TLS = &tls
	}
	return router
}

// qaPriority keeps a QA router ahead of the production router it is derived
// from. Traefik ranks routers by priority, which defaults to the rule length.
func qaPriority(src types.HTTPRouter) int {
	p := src.Priority
	if p == 0 {
		p = len(src.Rule)
	}
	if p >= qaRouterPriority {
		return p + 1
	}
	return qaRouterPriority
}

func setOrDeleteTCPQARouter(routers map[string]types.TCPRouter, name string, rule string, service string, route TCPRouteInput) {
	if strings.TrimSpace(rule) == "" {
		delete(routers, name)
		return
	}
	routers[name] = newTCPRouter(rule, service, route)
}

func serviceColorName(service string, color string) string {
	return service + "-" + color
}

func qaRouterName(service string, mode string) string {
	return service + "-qa-" + mode
}

// httpQARouterName keeps the original `<service>-qa-<mode>` name for the
// router named after the service and adds the router name for the others.
func httpQARouterName(service string, router string, mode string) string {
	if router == service {
		return qaRouterName(service, mode)
	}
	return service + "-qa-" + router + "-" + mode
}

func tcpQARouterName(service string, tcpRouter string, mode string) string {
	return service + "-qa-" + tcpRouter + "-tcp-" + mode
}

func hostModeRule(qa *state.QAModes) string {
	if qa == nil || strings.TrimSpace(qa.Host) == "" {
		return ""
	}
	value := strings.TrimSpace(qa.Host)
	if strings.Contains(value, "Host(") {
		return value
	}
	return fmt.Sprintf("Host(`%s`)", value)
}

func tcpHostModeRule(qa *state.QAModes) string {
	if qa == nil || strings.TrimSpace(qa.Host) == "" {
		return ""
	}
	value := strings.TrimSpace(qa.Host)
	if strings.Contains(value, "HostSNI(") {
		return value
	}
	if strings.Contains(value, "Host(") {
		return strings.Replace(value, "Host(", "HostSNI(", 1)
	}
	return fmt.Sprintf("HostSNI(`%s`)", value)
}

// headerModeExpr and cookieModeExpr use the v3 matcher names unless the
// router opts into ruleSyntax v2, where they are Headers / HeadersRegexp.
func headerModeExpr(qa *state.QAModes, ruleSyntax string) string {
	if qa == nil || strings.TrimSpace(qa.Headers) == "" {
		return ""
	}
	parts := strings.SplitN(strings.TrimSpace(qa.Headers), "=", 2)
	if len(parts) != 2 {
		return ""
	}
	name := strings.TrimSpace(parts[0])
	value := strings.TrimSpace(parts[1])
	if name == "" || value == "" {
		return ""
	}
	fn := "Header"
	if ruleSyntax == "v2" {
		fn = "Headers"
	}
	return fmt.Sprintf("%s(`%s`, `%s`)", fn, name, value)
}

func cookieModeExpr(qa *state.QAModes, ruleSyntax string) string {
	if qa == nil || strings.TrimSpace(qa.Cookies) == "" {
		return ""
	}
	parts := strings.SplitN(strings.TrimSpace(qa.Cookies), "=", 2)
	if len(parts) != 2 {
		return ""
	}
	name := strings.TrimSpace(parts[0])
	value := strings.TrimSpace(parts[1])
	if name == "" || value == "" {
		return ""
	}
	needle := regexp.QuoteMeta(name + "=" + value)
	fn := "HeaderRegexp"
	if ruleSyntax == "v2" {
		fn = "HeadersRegexp"
	}
	return fmt.Sprintf("%s(`Cookie`, `(^|;\\s*)%s(;|$)`)", fn, needle)
}

func ipModeExpr(qa *state.QAModes) string {
	if qa == nil || strings.TrimSpace(qa.IP) == "" {
		return ""
	}
	value := strings.TrimSpace(qa.IP)
	if strings.Contains(value, "ClientIP(") {
		return value
	}
	return fmt.Sprintf("ClientIP(`%s`)", value)
}

func tcpIPModeExpr(qa *state.QAModes) string {
	if qa == nil || strings.TrimSpace(qa.IP) == "" {
		return ""
	}
	value := strings.TrimSpace(qa.IP)
	if strings.Contains(value, "ClientIP(") {
		return value
	}
	return fmt.Sprintf("ClientIP(`%s`)", value)
}

func appendRule(base string, expr string) string {
	base = strings.TrimSpace(base)
	expr = strings.TrimSpace(expr)
	if base == "" {
		return expr
	}
	if expr == "" {
		return ""
	}
	if strings.Contains(base, "||") {
		// && binds tighter than ||; without parentheses the QA condition
		// would apply to the last alternative only and route production
		// traffic matching the others to green.
		base = "(" + base + ")"
	}
	return base + " && " + expr
}
