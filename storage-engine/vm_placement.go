package storage

import "slices"

const (
	MaxVdevFailures = 3
	MaxPolicyPools  = 64

	VMStorageAny        = "any"
	VMStorageSolidState = "solid-state"
)

// ZFSVMPlacement describes observed properties of the pool's durable vdevs.
// VdevFailures counts Linux-visible ZFS device failures, not host or controller failures.
type ZFSVMPlacement struct {
	VdevFailures uint8 `json:"vdevFailures"`
	SolidState   bool  `json:"solidState"`
}

type VMStorageConstraints struct {
	VdevFailures   uint8  `json:"vdevFailures"`
	Media          string `json:"media"`
	MinimumFreeGiB uint64 `json:"minimumFreeGiB"`
}

func (c VMStorageConstraints) Valid() bool {
	return c.VdevFailures <= MaxVdevFailures && c.MinimumFreeGiB <= ^uint64(0)>>30 &&
		(c.Media == VMStorageAny || c.Media == VMStorageSolidState)
}

type VMStorageRequirements struct {
	VMStorageConstraints
	PoolGUIDs []string `json:"poolGuids,omitempty"`
}

func (r VMStorageRequirements) Valid() bool {
	if !r.VMStorageConstraints.Valid() || len(r.PoolGUIDs) > MaxPolicyPools {
		return false
	}
	seen := make(map[string]bool, len(r.PoolGUIDs))
	for _, guid := range r.PoolGUIDs {
		if !ValidZFSGUID(guid) || seen[guid] {
			return false
		}
		seen[guid] = true
	}
	return true
}

func (r VMStorageRequirements) allowsPool(guid string) bool {
	return len(r.PoolGUIDs) == 0 || slices.Contains(r.PoolGUIDs, guid)
}

const (
	VMStoragePoolUnavailable = "vm_zfs_pool_unavailable"
	VMStoragePolicyMismatch  = "vm_storage_policy_mismatch"
	VMStorageCapacity        = "vm_disk_capacity"
)

// CheckPool also accepts an allocation of zero to check headroom after creation.
func (c VMStorageConstraints) CheckPool(pool ZFSPool, allocation uint64) string {
	if !ValidZFSGUID(pool.GUID) || pool.Health != "ONLINE" || pool.VMVolumeAvailableBytes == nil {
		return VMStoragePoolUnavailable
	}
	if c.VdevFailures != 0 && (pool.VMPlacement == nil || pool.VMPlacement.VdevFailures < c.VdevFailures) {
		return VMStoragePolicyMismatch
	}
	if c.Media == VMStorageSolidState && (pool.VMPlacement == nil || !pool.VMPlacement.SolidState) {
		return VMStoragePolicyMismatch
	}
	available := *pool.VMVolumeAvailableBytes
	if allocation > available || c.MinimumFreeGiB<<30 > available-allocation {
		return VMStorageCapacity
	}
	return ""
}

// SelectPool chooses the eligible pool with the most free bytes. A GUID tie
// breaker makes the result independent of host enumeration order.
func (r VMStorageRequirements) SelectPool(pools []ZFSPool, requested string, allocation uint64) (ZFSPool, string) {
	var selected ZFSPool
	reason := VMStoragePolicyMismatch
	if requested != "" {
		reason = VMStoragePoolUnavailable
	}
	for _, pool := range pools {
		if requested != "" && pool.GUID != requested {
			continue
		}
		blocked := r.VMStorageConstraints.CheckPool(pool, allocation)
		if !r.allowsPool(pool.GUID) {
			blocked = VMStoragePolicyMismatch
		}
		if requested != "" {
			return pool, blocked
		}
		if blocked != "" {
			if blocked == VMStorageCapacity {
				reason = blocked
			}
			continue
		}
		if selected.VMVolumeAvailableBytes == nil ||
			*pool.VMVolumeAvailableBytes > *selected.VMVolumeAvailableBytes ||
			(*pool.VMVolumeAvailableBytes == *selected.VMVolumeAvailableBytes && pool.GUID < selected.GUID) {
			selected = pool
		}
	}
	if selected.GUID != "" {
		return selected, ""
	}
	return ZFSPool{}, reason
}
