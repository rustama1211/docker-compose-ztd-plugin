package traefik

import (
	"sort"
	"strconv"
	"strings"

	"github.com/ku9nov/docker-compose-ztd-plugin/internal/types"
)

// TCPRouteInput describes one TCP router discovered from container labels.
// It is shared by the rolling generator and the blue-green/canary writers so
// every strategy emits the same router options (entrypoints, middlewares, TLS).
type TCPRouteInput struct {
	RouterName      string
	Rule            string
	RouterService   string
	BackendPort     string
	BackendBaseName string
	EntryPoints     []string
	Middlewares     []string
	// TLSEnabled is true when the router has TLS turned on. TLS carries the
	// full TLS options (passthrough, certResolver, options) parsed from labels;
	// when TLS is nil but TLSEnabled is true an empty `tls: {}` block is used.
	TLSEnabled bool
	TLS        *types.TCPRouterTLS
}

type tcpRouterMeta = TCPRouteInput

// collectTCPRouterMeta expects label keys that are already lowercased
// (see normalizeLabelKeys).
func collectTCPRouterMeta(labels map[string]string) []tcpRouterMeta {
	names := tcpRouterNames(labels)
	routers := make([]tcpRouterMeta, 0, len(names))
	for _, name := range names {
		rule := labels["traefik.tcp.routers."+name+".rule"]
		routerService := labels["traefik.tcp.routers."+name+".service"]
		if routerService == "" {
			routerService = name
		}
		port := labels["traefik.tcp.services."+routerService+".loadbalancer.server.port"]
		if rule == "" || port == "" {
			continue
		}
		tls := extractTCPRouterTLS(labels, name)
		routers = append(routers, tcpRouterMeta{
			RouterName:      name,
			Rule:            rule,
			RouterService:   routerService,
			BackendPort:     port,
			BackendBaseName: normalizeTCPServiceBaseName(routerService),
			EntryPoints:     splitEntryPoints(labels["traefik.tcp.routers."+name+".entrypoints"]),
			Middlewares:     splitEntryPoints(labels["traefik.tcp.routers."+name+".middlewares"]),
			TLSEnabled:      tls != nil,
			TLS:             tls,
		})
	}
	return routers
}

// ExtractTCPRoutes parses TCP routers from raw container labels. Label keys
// are matched case-insensitively, the same way the rolling generator does.
func ExtractTCPRoutes(labels map[string]string) []TCPRouteInput {
	meta := collectTCPRouterMeta(normalizeLabelKeys(labels))
	routes := make([]TCPRouteInput, 0, len(meta))
	for _, item := range meta {
		route := item
		route.EntryPoints = append([]string{}, item.EntryPoints...)
		route.Middlewares = append([]string{}, item.Middlewares...)
		route.TLS = item.routerTLS()
		routes = append(routes, route)
	}
	return routes
}

// routerTLS returns a copy of the TLS block to put on a generated router, or
// nil when TLS is disabled.
func (r TCPRouteInput) routerTLS() *types.TCPRouterTLS {
	if r.TLS != nil {
		cp := *r.TLS
		return &cp
	}
	if r.TLSEnabled {
		return &types.TCPRouterTLS{}
	}
	return nil
}

func normalizeTCPServiceBaseName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimSuffix(name, "-blue")
	name = strings.TrimSuffix(name, "-green")
	name = strings.TrimSuffix(name, "_old")
	name = strings.TrimSuffix(name, "_new")
	return name
}

func tcpRouterNames(labels map[string]string) []string {
	set := map[string]struct{}{}
	for key := range labels {
		if strings.HasPrefix(key, "traefik.tcp.routers.") {
			parts := strings.Split(key, ".")
			if len(parts) >= 4 {
				set[parts[3]] = struct{}{}
			}
		}
	}

	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func splitEntryPoints(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseTLSLabel(raw string) bool {
	enabled, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return enabled
}
