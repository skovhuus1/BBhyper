package compute

import "virtualization-platform/cluster-engine"

type VMOwnershipRegistration struct {
	Claim    cluster.Claim `json:"claim"`
	Revision string        `json:"revision"`
}

func (request VMOwnershipRegistration) Valid() bool {
	return request.Claim.Valid() && request.Claim.Generation == 1 && ValidMediaDigest(request.Revision)
}
