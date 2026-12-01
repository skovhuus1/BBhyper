package update

import "regexp"

var bootstrapAgentID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

type BootstrapAgentReceipt struct {
	AgentID     string `json:"agentId"`
	ManifestID  string `json:"manifestId"`
	Version     string `json:"version"`
	Endpoint    string `json:"endpoint"`
	Token       string `json:"token"`
	Certificate string `json:"certificate"`
}
