//go:build acceptance

package monitor_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/retry"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	provideracctest "github.com/uptimerobot/terraform-provider-uptimerobot/internal/provider/acctest"
)

func TestAccMonitorResource_HostTargets(t *testing.T) {
	for _, tc := range []struct{ monitorType, settings string }{
		{"PING", ""},
		{"PORT", "port = 443"},
		{"UDP", `port = 53
  config = { udp = { packet_loss_threshold = 100 } }`},
	} {
		t.Run(tc.monitorType, func(t *testing.T) {
			name := provideracctest.RandomName("acc-host")
			host := provideracctest.UniqueDomain(name)
			nextHost := provideracctest.UniqueDomain(name + "-new")
			config := func(name, host string) string {
				return provideracctest.ProviderConfig() + fmt.Sprintf(`
resource "uptimerobot_monitor" "test" {
  name     = %q
  type     = %q
  url      = "https://%s/health"
  interval = 300
  %s
}
`, name, tc.monitorType, host, tc.settings)
			}
			var createdID string
			check := func(target string) resource.TestCheckFunc {
				return checkMonitorURL(t, &createdID, "https://"+target+"/health", target, host)
			}
			updated := config(name+"-renamed", nextHost)
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { provideracctest.PreCheck(t) },
				ProtoV6ProviderFactories: provideracctest.ProtoV6ProviderFactories,
				CheckDestroy:             provideracctest.CheckMonitorDestroy,
				Steps: []resource.TestStep{
					{Config: config(name, host), Check: check(host)},
					{Config: config(name+"-renamed", host), Check: check(host)},
					{Config: updated, Check: check(nextHost)},
					{Config: updated, PlanOnly: true},
				},
			})
		})
	}
}

func TestAccMonitorResource_URLCase(t *testing.T) {
	for _, createUppercase := range []bool{false, true} {
		label := "update host case"
		if createUppercase {
			label = "create uppercase"
		}
		t.Run(label, func(t *testing.T) {
			name := provideracctest.RandomName("acc-url-case")
			// A unique path alone can also match a host-only monitor on example.com.
			host := provideracctest.UniqueDomain(name)
			lowerURL := "https://" + host + "/Health"
			upperURL := "HTTPS://" + strings.ToUpper(host) + "/Health"
			createURL := lowerURL
			if createUppercase {
				createURL = upperURL
			}
			var createdID string
			check := func(url string) resource.TestCheckFunc {
				return checkMonitorURL(t, &createdID, url, lowerURL, lowerURL)
			}
			lookupConfig := testAccMonitorResourceConfigWithURL(name+"-updated", upperURL) + fmt.Sprintf(`
data "uptimerobot_monitor" "by_url" {
  url = %q
}
data "uptimerobot_monitors" "by_url" {
  url = %q
}
`, upperURL, upperURL)
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { provideracctest.PreCheck(t) },
				ProtoV6ProviderFactories: provideracctest.ProtoV6ProviderFactories,
				CheckDestroy:             provideracctest.CheckMonitorDestroy,
				Steps: []resource.TestStep{
					{Config: testAccMonitorResourceConfigWithURL(name, createURL), Check: check(createURL)},
					{Config: testAccMonitorResourceConfigWithURL(name, upperURL), Check: check(upperURL)},
					{Config: testAccMonitorResourceConfigWithURL(name+"-updated", upperURL), Check: check(upperURL)},
					{Config: testAccMonitorResourceConfigWithURL(name+"-updated", upperURL), PlanOnly: true},
					{
						PreConfig: func() {
							waitForURLCaseMonitorInList(t, createdID, lowerURL)
						},
						Config: lookupConfig,
						Check: resource.ComposeAggregateTestCheckFunc(
							check(upperURL),
							resource.TestCheckResourceAttr("data.uptimerobot_monitor.by_url", "url", upperURL),
							resource.TestCheckResourceAttrPair("data.uptimerobot_monitor.by_url", "id", "uptimerobot_monitor.test", "id"),
							resource.TestCheckResourceAttr("data.uptimerobot_monitors.by_url", "ids.#", "1"),
							resource.TestCheckResourceAttrPair("data.uptimerobot_monitors.by_url", "ids.0", "uptimerobot_monitor.test", "id"),
						),
					},
					{Config: lookupConfig, PlanOnly: true},
				},
			})
		})
	}
}

func checkMonitorURL(t *testing.T, createdID *string, configured, stored, original string) resource.TestCheckFunc {
	t.Helper()
	const addr = "uptimerobot_monitor.test"
	return resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(addr, "url", configured),
		resource.TestCheckResourceAttrWith(addr, "id", func(id string) error {
			if *createdID == "" {
				*createdID = id
			} else if id != *createdID {
				return fmt.Errorf("monitor replaced: ID changed from %s to %s", *createdID, id)
			}
			monitorID, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				return err
			}
			api := provideracctest.APIClient()
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			return retry.RetryContext(ctx, 90*time.Second, func() *retry.RetryError {
				monitor, err := api.GetMonitor(ctx, monitorID)
				if err != nil {
					return retry.NonRetryableError(err)
				}
				if monitor.ID != monitorID {
					return retry.NonRetryableError(fmt.Errorf("API returned monitor %d, want %d", monitor.ID, monitorID))
				}
				if monitor.URL == stored {
					return nil
				}
				mismatch := fmt.Errorf("API URL = %q, want %q", monitor.URL, stored)
				// A replica can briefly return the previous host after an in-place update.
				if monitor.URL == original {
					return retry.RetryableError(mismatch)
				}
				return retry.NonRetryableError(mismatch)
			})
		}),
	)
}

// URL-only lookups read the unfiltered list, which has a separate API cache from
// name-filtered lists. Wait for that exact list to expose the created monitor.
func waitForURLCaseMonitorInList(t *testing.T, id, url string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	api := provideracctest.APIClient()
	for {
		monitors, err := api.GetMonitors(ctx)
		if err == nil {
			for _, monitor := range monitors {
				if strconv.FormatInt(monitor.ID, 10) == id && monitor.URL == url {
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("monitor %s with URL %q was not visible in the unfiltered list: %v (last API error: %v)", id, url, ctx.Err(), err)
		case <-time.After(5 * time.Second):
		}
	}
}
