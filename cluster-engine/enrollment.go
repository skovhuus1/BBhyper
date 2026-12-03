package cluster

// OwnershipEnrollment contains the per-node public trust and private client
// identity issued by the cluster administrator.
type OwnershipEnrollment struct {
	ClusterID    string   `json:"clusterId"`
	EtcdCluster  uint64   `json:"etcdClusterId"`
	NodeID       string   `json:"nodeId"`
	Endpoints    []string `json:"endpoints"`
	Certificates []byte   `json:"certificates"`
	Client       []byte   `json:"clientCertificate"`
	ClientKey    []byte   `json:"clientKey"`
}
