package update

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
)

// NodePreview is suitable for the management API. Backed-up contents and
// hashes of local configuration files stay on the node.
type NodePreview struct {
	ManifestID       string   `json:"manifestId"`
	PlanID           string   `json:"planId"`
	Channel          string   `json:"channel"`
	InstalledVersion string   `json:"installedVersion"`
	Version          string   `json:"version"`
	Add              int      `json:"add"`
	Replace          int      `json:"replace"`
	Keep             int      `json:"keep"`
	ReviewConfig     []string `json:"reviewConfig"`
	Prepared         bool     `json:"prepared"`
	Reused           bool     `json:"reused"`
}

func PlanCachedNode(ctx context.Context, cache, manifestID, channel, systemPath, transactions, expectedPlan string, keys []ed25519.PublicKey) (NodePreview, error) {
	source, err := openCachedUpdateRoot(cache, manifestID)
	if err != nil {
		return NodePreview{}, err
	}
	defer source.Close()
	release, err := readSignedUpdate(source, keys)
	if err != nil {
		return NodePreview{}, err
	}
	if release.id() != manifestID {
		return NodePreview{}, errors.New("cached manifest differs from the selected release")
	}
	system, err := os.OpenRoot(systemPath)
	if err != nil {
		return NodePreview{}, err
	}
	defer system.Close()
	var preview NodePreview
	if expectedPlan == "" {
		plan, err := PlanNodeUpdate(ctx, source, system, channel, keys)
		if err != nil {
			return NodePreview{}, err
		}
		preview = summarizeNodePlan(plan)
	} else {
		prepared, err := PrepareNodeUpdate(ctx, source, system, transactions, channel, expectedPlan, keys)
		if err != nil {
			return NodePreview{}, err
		}
		preview = summarizeNodePlan(prepared.Plan)
		preview.Prepared, preview.Reused = true, prepared.Reused
	}
	if preview.ManifestID != manifestID {
		return NodePreview{}, errors.New("cached manifest changed during node planning")
	}
	return preview, nil
}

func summarizeNodePlan(plan NodeUpdatePlan) NodePreview {
	result := NodePreview{ManifestID: plan.ID, PlanID: plan.PlanID, Channel: plan.Manifest.Channel,
		InstalledVersion: plan.InstalledVersion, Version: plan.Manifest.Version, ReviewConfig: []string{}}
	for _, file := range plan.Files {
		switch file.Action {
		case "add":
			result.Add++
		case "replace":
			result.Replace++
		case "keep":
			result.Keep++
		case "review-config":
			result.ReviewConfig = append(result.ReviewConfig, file.Path)
		}
	}
	return result
}

func (p NodePreview) Valid(manifestID, channel, expectedPlan string) bool {
	if p.ManifestID != manifestID || !ValidID(p.PlanID) || p.Channel != channel ||
		p.Prepared != (expectedPlan != "") || (p.Prepared && p.PlanID != expectedPlan) ||
		(p.Reused && !p.Prepared) || p.ReviewConfig == nil || p.Add < 0 || p.Replace < 0 || p.Keep < 0 ||
		p.Add > maxPackageEntries || p.Replace > maxPackageEntries || p.Keep > maxPackageEntries {
		return false
	}
	count := p.Add + p.Replace + p.Keep + len(p.ReviewConfig)
	if count == 0 || count > maxPackageEntries || len(p.ReviewConfig) > 32 {
		return false
	}
	seen := make(map[string]bool, len(p.ReviewConfig))
	for _, name := range p.ReviewConfig {
		if _, config, allowed := nodeFileType(name); !allowed || !config || seen[name] {
			return false
		}
		seen[name] = true
	}
	return (Policy{InstalledVersion: p.InstalledVersion, Channel: channel}).check(Manifest{Version: p.Version, Channel: p.Channel}) == nil
}
