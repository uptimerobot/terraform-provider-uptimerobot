package monitor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
)

var errMonitorIdentity = errors.New("cannot verify monitor identity")

func verifyManagedMonitorType(monitorType string) error {
	if strings.EqualFold(strings.TrimSpace(monitorType), string(client.MonitorTypeThirdPartyService)) {
		return fmt.Errorf("%w: uptimerobot_monitor cannot manage third-party service monitors", errMonitorIdentity)
	}
	if !slices.Contains(managedMonitorTypes, monitorType) {
		return fmt.Errorf("%w: missing or unsupported type for uptimerobot_monitor", errMonitorIdentity)
	}
	return nil
}

func verifyMonitorIdentity(id int64, expectedType string, m *client.Monitor) error {
	if m == nil || id <= 0 || m.ID != id {
		return fmt.Errorf("%w: expected monitor ID %d", errMonitorIdentity, id)
	}
	if err := verifyManagedMonitorType(m.Type); err != nil {
		return fmt.Errorf("monitor %d: %w", id, err)
	}
	if expectedType != "" && expectedType != m.Type {
		return fmt.Errorf("%w: unexpected type %s for monitor %d", errMonitorIdentity, m.Type, id)
	}
	return nil
}

// Terraform can skip refresh, and the monitor endpoints are shared by all types.
func (r *monitorResource) getManagedMonitor(ctx context.Context, id int64, expectedType string) (*client.Monitor, error) {
	m, err := r.client.GetMonitor(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := verifyMonitorIdentity(id, expectedType, m); err != nil {
		return nil, err
	}
	return m, nil
}
