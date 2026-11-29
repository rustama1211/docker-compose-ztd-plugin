package traefik

import "github.com/ku9nov/docker-compose-ztd-plugin/internal/types"

// newTCPRouter builds a TCP router for the given rule and target service,
// carrying over entrypoints, middlewares and TLS options from route.
func newTCPRouter(rule string, service string, route TCPRouteInput) types.TCPRouter {
	router := types.TCPRouter{
		Rule:    rule,
		Service: service,
	}
	if len(route.EntryPoints) > 0 {
		router.EntryPoints = append([]string{}, route.EntryPoints...)
	}
	if len(route.Middlewares) > 0 {
		router.Middlewares = append([]string{}, route.Middlewares...)
	}
	router.TLS = route.routerTLS()
	return router
}
