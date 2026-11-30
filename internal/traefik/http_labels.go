package traefik

import (
	"fmt"
	"sort"
	"strconv"

	"github.com/ku9nov/docker-compose-ztd-plugin/internal/types"
)

// HTTPRouteInput is the HTTP routing of one compose service, parsed from its
// container labels. The rolling generator and the blue-green / canary
// writers all use it, so every strategy honours the same HTTP labels.
type HTTPRouteInput struct {
	// Routers holds every HTTP router declared in the labels, keyed by router
	// name. A router without a `.service` label targets the compose service.
	Routers map[string]types.HTTPRouter
	// Service describes the load balancer of the compose service.
	Service HTTPServiceTemplate
	// Middlewares holds every traefik.http.middlewares.* definition.
	Middlewares map[string]map[string]any
}

// HTTPServiceTemplate holds the load balancer options of a compose service.
// Servers are filled in per container set by loadBalancer.
type HTTPServiceTemplate struct {
	Scheme       string
	Port         string
	ServerWeight *int
	// Options carries every load balancer option except Servers.
	Options types.HTTPLoadBalancer
}

// ExtractHTTPRoutes parses HTTP routers, the load balancer options of
// serviceName and middlewares from raw container labels. Label keys are
// matched case-insensitively.
func ExtractHTTPRoutes(labels map[string]string, serviceName string) *HTTPRouteInput {
	routes := extractHTTPRoutes(normalizeLabelKeys(labels), serviceName)
	return &routes
}

// extractHTTPRoutes expects label keys that are already lowercased
// (see normalizeLabelKeys).
func extractHTTPRoutes(labels map[string]string, serviceName string) HTTPRouteInput {
	return HTTPRouteInput{
		Routers:     extractHTTPRouters(labels, serviceName),
		Service:     extractHTTPServiceTemplate(labels, serviceName),
		Middlewares: extractMiddlewares(labels),
	}
}

// extractHTTPRouters discovers router names from label keys, so one compose
// service can declare several routers under arbitrary names (e.g.
// "catchall"), not just a router matching the compose service name.
func extractHTTPRouters(labels map[string]string, serviceName string) map[string]types.HTTPRouter {
	routers := map[string]types.HTTPRouter{}
	for _, rtrName := range httpRouterNames(labels) {
		prefix := "traefik.http.routers." + rtrName
		routerRule := labels[prefix+".rule"]
		if routerRule == "" {
			continue
		}
		routerSvc := labels[prefix+".service"]
		if routerSvc == "" {
			routerSvc = serviceName
		}
		router := types.HTTPRouter{
			Rule:    routerRule,
			Service: routerSvc,
		}
		if eps := splitEntryPoints(labels[prefix+".entrypoints"]); len(eps) > 0 {
			router.EntryPoints = eps
		}
		if mws := splitEntryPoints(labels[prefix+".middlewares"]); len(mws) > 0 {
			router.Middlewares = mws
		}
		if pri := labels[prefix+".priority"]; pri != "" {
			if n, err := strconv.Atoi(pri); err == nil {
				router.Priority = n
			}
		}
		if rs := labels[prefix+".rulesyntax"]; rs != "" {
			router.RuleSyntax = rs
		}
		router.TLS = extractHTTPRouterTLS(labels, rtrName)
		routers[rtrName] = router
	}
	return routers
}

func extractHTTPServiceTemplate(labels map[string]string, serviceName string) HTTPServiceTemplate {
	prefix := "traefik.http.services." + serviceName + ".loadbalancer."
	tpl := HTTPServiceTemplate{
		Scheme: labels[prefix+"server.scheme"],
		Port:   labels[prefix+"server.port"],
	}
	if w := labels[prefix+"server.weight"]; w != "" {
		if n, err := strconv.Atoi(w); err == nil {
			tpl.ServerWeight = &n
		}
	}
	if pph := labels[prefix+"passhostheader"]; pph != "" {
		b := pph == "true"
		tpl.Options.PassHostHeader = &b
	}
	if fi := labels[prefix+"responseforwarding.flushinterval"]; fi != "" {
		tpl.Options.ResponseForwarding = &types.ResponseForwarding{FlushInterval: fi}
	}
	tpl.Options.HealthCheck = extractHealthCheck(labels, serviceName)
	tpl.Options.Sticky = extractSticky(labels, serviceName)
	tpl.Options.Strategy = labels[prefix+"strategy"]
	tpl.Options.ServersTransport = labels[prefix+"serverstransport"]
	return tpl
}

// loadBalancer builds the load balancer for the given container endpoints
// (short container IDs or hostnames).
func (t HTTPServiceTemplate) loadBalancer(endpoints []string) *types.HTTPLoadBalancer {
	scheme := t.Scheme
	if scheme == "" {
		scheme = "http"
	}
	port := t.Port
	if port == "" {
		port = "80"
	}
	lb := t.Options
	lb.Servers = make([]types.HTTPServer, 0, len(endpoints))
	for _, endpoint := range endpoints {
		srv := types.HTTPServer{URL: scheme + "://" + endpoint + ":" + port}
		if t.ServerWeight != nil {
			w := *t.ServerWeight
			srv.Weight = &w
		}
		lb.Servers = append(lb.Servers, srv)
	}
	return &lb
}

// routerNames returns router names in a stable order.
func (r *HTTPRouteInput) routerNames() []string {
	names := make([]string, 0, len(r.Routers))
	for name := range r.Routers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// resolveHTTPRoutes returns the HTTP routing for a blue-green / canary
// write. When routes is nil it is built from the legacy single-router fields.
// If no router targets service, a router named after the service is added so
// the service stays reachable (`rule` or Host(`<service>.local`)).
func resolveHTTPRoutes(routes *HTTPRouteInput, service string, rule string, port string, hc *types.HealthChecks) *HTTPRouteInput {
	if routes == nil {
		routes = &HTTPRouteInput{
			Service: HTTPServiceTemplate{
				Port:    port,
				Options: types.HTTPLoadBalancer{HealthCheck: hc},
			},
		}
	} else {
		cp := *routes
		routes = &cp
	}
	routers := make(map[string]types.HTTPRouter, len(routes.Routers)+1)
	managed := 0
	for name, router := range routes.Routers {
		routers[name] = router
		if router.Service == service {
			managed++
		}
	}
	if _, taken := routers[service]; managed == 0 && !taken {
		if rule == "" {
			rule = fmt.Sprintf("Host(`%s.local`)", service)
		}
		routers[service] = types.HTTPRouter{Rule: rule, Service: service}
	}
	routes.Routers = routers
	return routes
}

func mergeHTTPMiddlewares(cfg *types.HTTPConfig, middlewares map[string]map[string]any) {
	if len(middlewares) == 0 {
		return
	}
	if cfg.Middlewares == nil {
		cfg.Middlewares = map[string]map[string]any{}
	}
	for name, mw := range middlewares {
		cfg.Middlewares[name] = mw
	}
}
