package traefik

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ku9nov/docker-compose-ztd-plugin/internal/configio"
	"github.com/ku9nov/docker-compose-ztd-plugin/internal/types"
)

type CanaryConfigInput struct {
	Service string
	// ProductionRule, Port and HealthCheck describe a single HTTP router and
	// are used only when HTTP is nil.
	ProductionRule string
	Port           string
	OldIDs         []string
	NewIDs         []string
	NewWeight      int
	TCPRouters     []TCPRouteInput
	HealthCheck    *types.HealthChecks
	// HTTP is the full HTTP routing parsed from labels (see ExtractHTTPRoutes).
	HTTP *HTTPRouteInput
}

func ApplyCanaryConfig(path string, input CanaryConfigInput) error {
	if strings.TrimSpace(input.Service) == "" {
		return fmt.Errorf("service is required")
	}
	if input.HTTP == nil && strings.TrimSpace(input.ProductionRule) == "" {
		return fmt.Errorf("production rule is required")
	}
	if input.NewWeight < 0 || input.NewWeight > 100 {
		return fmt.Errorf("new weight must be between 0 and 100")
	}

	oldWeight := 100 - input.NewWeight
	if oldWeight > 0 && len(input.OldIDs) == 0 {
		return fmt.Errorf("old containers are required when old weight is %d", oldWeight)
	}
	if input.NewWeight > 0 && len(input.NewIDs) == 0 {
		return fmt.Errorf("new containers are required when new weight is %d", input.NewWeight)
	}

	httpRoutes := resolveHTTPRoutes(input.HTTP, input.Service, input.ProductionRule, input.Port, input.HealthCheck)

	cfg, err := readDynamicConfig(path)
	if err != nil {
		return err
	}
	ensureHTTPConfig(&cfg)
	ensureTCPConfig(&cfg)

	oldService := canaryServiceName(input.Service, "old")
	newService := canaryServiceName(input.Service, "new")

	setOrDeleteHTTPService(cfg.HTTP.Services, oldService, input.OldIDs, httpRoutes.Service)
	setOrDeleteHTTPService(cfg.HTTP.Services, newService, input.NewIDs, httpRoutes.Service)

	weighted := make([]types.HTTPWeightedService, 0, 2)
	if oldWeight > 0 {
		weighted = append(weighted, types.HTTPWeightedService{
			Name:   oldService,
			Weight: oldWeight,
		})
	}
	if input.NewWeight > 0 {
		weighted = append(weighted, types.HTTPWeightedService{
			Name:   newService,
			Weight: input.NewWeight,
		})
	}
	if len(weighted) == 0 {
		return fmt.Errorf("both old and new weights are zero")
	}

	setOrDeleteWeightedHTTPService(cfg.HTTP.Services, input.Service, weighted, canaryWeightedSticky(httpRoutes.Service.Options.Sticky))
	// Routers keep targeting the compose service, which is now the weighted
	// old/new service, so they are written exactly as declared in labels.
	for _, name := range httpRoutes.routerNames() {
		cfg.HTTP.Routers[name] = httpRoutes.Routers[name]
	}
	mergeHTTPMiddlewares(cfg.HTTP, httpRoutes.Middlewares)

	for _, tcp := range input.TCPRouters {
		baseName := strings.TrimSpace(tcp.BackendBaseName)
		if baseName == "" {
			baseName = tcp.RouterService
		}

		oldTCPService := canaryServiceName(baseName, "old")
		newTCPService := canaryServiceName(baseName, "new")
		setOrDeleteTCPService(cfg.TCP.Services, oldTCPService, input.OldIDs, tcp.BackendPort)
		setOrDeleteTCPService(cfg.TCP.Services, newTCPService, input.NewIDs, tcp.BackendPort)

		tcpWeighted := make([]types.TCPWeightedService, 0, 2)
		if oldWeight > 0 {
			tcpWeighted = append(tcpWeighted, types.TCPWeightedService{
				Name:   oldTCPService,
				Weight: oldWeight,
			})
		}
		if input.NewWeight > 0 {
			tcpWeighted = append(tcpWeighted, types.TCPWeightedService{
				Name:   newTCPService,
				Weight: input.NewWeight,
			})
		}
		setOrDeleteWeightedTCPService(cfg.TCP.Services, tcp.RouterService, tcpWeighted)
		cfg.TCP.Routers[tcp.RouterName] = newTCPRouter(tcp.Rule, tcp.RouterService, tcp)
	}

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

func canaryServiceName(service string, side string) string {
	return service + "_" + side
}

// canaryWeightedSticky pins each client to the old or new side for the
// whole canary when the service uses sticky sessions, so a session does not
// bounce between versions. The cookie gets its own name so it does not clash
// with the per-server cookie used inside each side.
func canaryWeightedSticky(lb *types.Sticky) *types.Sticky {
	if lb == nil || lb.Cookie == nil {
		return nil
	}
	cookie := *lb.Cookie
	if cookie.Name != "" {
		cookie.Name += "_canary"
	}
	return &types.Sticky{Cookie: &cookie}
}
