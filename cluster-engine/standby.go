package cluster

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
)

type standbyEndpoint struct {
	Target            redfishTarget `json:"target"`
	Agent             string        `json:"agent"`
	Secret            string        `json:"secret"`
	CA                string        `json:"ca"`
	StatelessNonVoter bool          `json:"statelessNonVoter"`
	ValidUntil        time.Time     `json:"validUntil"`
}

// Only individually enrolled stateless, non-voting workers. Expiry can
// prevent another shutdown, but never strand a sleeping worker.
func CheckWorkerPower(ctx context.Context, dir, clusterID, agent string) error {
	_, err := setWorkerPower(ctx, dir, clusterID, agent, false, true)
	return err
}
func SetWorkerPower(ctx context.Context, dir, clusterID, agent string, wake bool) (bool, error) {
	return setWorkerPower(ctx, dir, clusterID, agent, wake, false)
}
func setWorkerPower(ctx context.Context, dir, clusterID, agent string, wake, check bool) (bool, error) {
	if !uuidPattern.MatchString(agent) || !filepath.IsAbs(dir) {
		return false, ErrOwnershipConflict
	}
	path := filepath.Join(dir, agent+".json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 65536 {
		return false, errors.New("missing or insecure standby enrollment")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var endpoint standbyEndpoint
	trust := x509.NewCertPool()
	if json.Unmarshal(data, &endpoint) != nil || endpoint.Agent != agent || !wake && (!endpoint.StatelessNonVoter || !endpoint.ValidUntil.After(time.Now())) || !trust.AppendCertsFromPEM([]byte(endpoint.CA)) {
		return false, ErrOwnershipConflict
	}
	c, err := newRedfishClient(clusterID, endpoint.Target, trust, endpoint.Secret)
	if err != nil {
		return false, err
	}
	defer c.client.CloseIdleConnections()
	if check {
		system, err := c.readSystem(ctx)
		if err != nil {
			return false, err
		}
		action := system.Actions["#ComputerSystem.Reset"]
		if system.PowerState != "On" || action.Target != system.Path+"/Actions/ComputerSystem.Reset" || !slices.Contains(action.ResetValues, "On") || !slices.Contains(action.ResetValues, "GracefulShutdown") {
			return false, ErrOwnershipConflict
		}
		return true, nil
	}
	return c.workerPower(ctx, wake)
}

func (c *redfishClient) workerPower(ctx context.Context, wake bool) (bool, error) {
	system, err := c.readSystem(ctx)
	if err != nil {
		return false, err
	}
	desired, from, reset := "Off", "On", "GracefulShutdown"
	if wake {
		desired, from, reset = "On", "Off", "On"
	}
	if system.PowerState == desired {
		return true, nil
	}
	if system.PowerState != from {
		return false, nil
	}
	action := system.Actions["#ComputerSystem.Reset"]
	path := system.Path + "/Actions/ComputerSystem.Reset"
	if action.Target != path || !slices.Contains(action.ResetValues, "On") || !slices.Contains(action.ResetValues, reset) {
		return false, ErrOwnershipConflict
	}
	body, _ := json.Marshal(map[string]string{"ResetType": reset})
	resp, err := c.request(ctx, http.MethodPost, path, string(body))
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 202 && resp.StatusCode != 204 {
		return false, errors.New("standby request rejected")
	}
	return false, nil
}
