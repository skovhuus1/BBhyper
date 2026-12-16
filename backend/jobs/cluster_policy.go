package jobs

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"os"
	"sort"
	"virtualization-platform/backend/auth"
	bmc "virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

type demand struct {
	Host                string
	Capacity, Used      int64
	Alarm, Empty, Fresh bool
}

func (d demand) load() int64 {
	if d.Capacity <= 0 {
		return 100
	}
	return 100 * d.Used / d.Capacity
}

type placementPolicy struct {
	High, Low, Reserve               int64
	Hardware, Pack, Automatic, Ready bool
	Hot, Standby                     string
}
type decision struct {
	Reason    string `json:"reason"`
	Source    string `json:"source,omitempty"`
	Target    string `json:"target,omitempty"`
	VM        string `json:"vm,omitempty"`
	Operation string `json:"operation,omitempty"`
}
type movable struct {
	VM, Source, Target string
	Size               int64
}

func (p *placementPolicy) choose(nodes []demand, options []movable) decision {
	sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].load() > nodes[j].load() })
	var free int64
	var source demand
	cause := "balanced"
	if len(nodes) < 2 {
		return decision{Reason: "membership"}
	}
	for _, n := range nodes {
		if n.Host == p.Standby && !n.Fresh {
			continue
		}
		if !n.Fresh || n.Capacity <= 0 || n.Used < 0 || n.Used > n.Capacity {
			p.Standby = ""
			return decision{Reason: "observation"}
		}
		if n.Host != p.Standby && !n.Alarm {
			free += n.Capacity - n.Used
		}
		if n.Alarm && p.Hardware && !n.Empty {
			source = n
			cause = "hardware"
		}
		if n.Host == p.Standby && !n.Empty {
			p.Standby = ""
		}
	}
	if p.Standby != "" && (free < p.Reserve || nodes[0].load() >= p.High || cause == "hardware" || len(nodes) < 3 || !p.Pack || !p.Automatic) {
		wake := p.Standby
		p.Standby = ""
		return decision{Reason: "wake", Target: wake}
	}
	if cause != "hardware" {
		if nodes[0].load() >= p.High {
			p.Hot = nodes[0].Host
		}
		for _, n := range nodes {
			if n.Host == p.Hot && n.load() > p.Low {
				source = n
				cause = "balance"
			}
		}
		if source.Host == "" {
			p.Hot = ""
			if p.Pack && p.Standby == "" && len(nodes) >= 3 && nodes[0].load() < p.Low {
				for i := len(nodes) - 1; i >= 0; i-- {
					n := nodes[i]
					if n.Alarm || free-n.Capacity < p.Reserve {
						continue
					}
					if n.Empty {
						if !p.Ready {
							return decision{Reason: "cooldown"}
						}
						if p.Automatic {
							p.Standby = n.Host
						}
						return decision{Reason: "standby", Source: n.Host}
					}
					source = n
					cause = "consolidate"
					break
				}
			}
		}
	}
	if source.Host == "" {
		return decision{Reason: cause}
	}
	if !p.Ready && cause != "hardware" {
		return decision{Reason: "cooldown"}
	}
	best := decision{Reason: "capacity_or_compatibility", Source: source.Host}
	score := int64(-1)
	for _, option := range options {
		if option.Source != source.Host || option.Size <= 0 || option.Target == source.Host || !compute.ValidID(option.VM) {
			continue
		}
		for _, n := range nodes {
			if n.Host != option.Target || n.Alarm || n.Host == p.Standby || n.Capacity-n.Used < option.Size || free-option.Size < p.Reserve {
				continue
			}
			after := 100 * (n.Used + option.Size) / n.Capacity
			gain := source.load() - after
			if cause == "balance" && (gain < 5 || after >= p.High) {
				continue
			}
			if cause == "consolidate" && after >= p.Low {
				continue
			}
			if cause != "balance" {
				gain = 100 - after
			}
			if gain > score {
				score = gain
				best = decision{Reason: cause, Source: source.Host, Target: n.Host, VM: option.VM}
			}
		}
	}
	return best
}

func (s *Service) evaluatePolicy(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var actor auth.User
		var cluster string
		var p placementPolicy
		err := tx.QueryRow(ctx, `SELECT c.id::text,c.organization_id::text,p.actor_id::text,p.high,p.low,p.reserve_mib,p.evacuate_hardware,p.consolidate,p.mode='automatic',now()>=p.next_move,coalesce(p.hot::text,''),coalesce(p.standby::text,'')
 FROM cluster_policy p JOIN host_clusters c ON c.id=p.cluster_id WHERE p.checked_at<now()-interval '15 seconds'
 AND NOT EXISTS(SELECT FROM cluster_rollouts r WHERE r.cluster_id=c.id AND r.state IN ('running','paused'))
 ORDER BY p.checked_at,c.id LIMIT 1 FOR UPDATE OF p,c SKIP LOCKED`).Scan(&cluster, &actor.OrganizationID, &actor.ID, &p.High, &p.Low, &p.Reserve, &p.Hardware, &p.Pack, &p.Automatic, &p.Ready, &p.Hot, &p.Standby)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var allowed bool
		err = tx.QueryRow(ctx, `SELECT count(DISTINCT rp.permission_id)=2 FROM users u JOIN role_assignments a ON a.user_id=u.id AND a.scope_kind='organization' AND a.scope_id=u.organization_id JOIN role_permissions rp ON rp.role_id=a.role_id WHERE u.id=$1 AND u.organization_id=$2 AND u.disabled_at IS NULL AND rp.permission_id IN ('updates.manage','vms.power')`, actor.ID, actor.OrganizationID).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			_, err = tx.Exec(ctx, `UPDATE cluster_policy SET mode='advisory',standby=NULL,checked_at=now(),decision='{"reason":"permission"}' WHERE cluster_id=$1`, cluster)
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id::text,coalesce(capacity,0),coalesce(used,-1),alarm,empty,coalesce(fresh,false) FROM cluster_pressure WHERE cluster_id=$1 ORDER BY id`, cluster)
		if err != nil {
			return err
		}
		nodes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[demand])
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT a.external_id,a.host_id::text,b.host_id::text,(a.observed_state->>'totalMemory')::bigint/1048576
 FROM host_resources a JOIN host_connections h ON a.host_id=h.id JOIN host_connections k ON k.cluster_id=h.cluster_id AND k.id<>h.id JOIN host_resources b ON b.host_id=k.id AND b.kind='vm' AND b.external_id=a.external_id
 WHERE h.cluster_id=$1 AND a.kind='vm' AND a.present AND b.present AND a.observation_valid AND b.observation_valid
 AND least(a.observed_at,b.observed_at)>now()-interval '2 minutes' AND a.observed_state->>'status'='running' AND b.observed_state->>'status'='stopped'
 AND a.observed_state->>'totalMemory' IS NOT NULL ORDER BY 1,2,3`, cluster)
		if err != nil {
			return err
		}
		options, err := pgx.CollectRows(rows, pgx.RowToStructByPos[movable])
		if err != nil {
			return err
		}
		d := p.choose(nodes, options)
		if d.Reason == "standby" && p.Automatic {
			var agent string
			err = tx.QueryRow(ctx, `SELECT agent_id::text FROM host_connections WHERE id=$1 AND cluster_id=$2 AND capabilities->>'installationRole'='compute' AND NOT EXISTS(SELECT FROM worker_power WHERE cluster_id=$2)`, d.Source, cluster).Scan(&agent)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if err != nil || bmc.CheckWorkerPower(ctx, os.Getenv("BBHYPER_STANDBY_DIR"), cluster, agent) != nil {
				p.Standby = ""
				d.Reason = "standby_not_enrolled"
			}
		}
		if d.VM != "" && p.Standby != "" {
			d = decision{Reason: "wake", Target: p.Standby}
			p.Standby = ""
		}
		if d.VM != "" && p.Automatic {
			d.Operation = compute.NewID()
			if err = startEvacuation(ctx, tx, actor, cluster, RolloutApproval{ID: d.Operation, Approved: true, Action: "migrate", Source: d.Source, Target: d.Target, VM: d.VM}); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE cluster_policy SET checked_at=now(),hot=NULLIF($2,'')::uuid,standby=NULLIF($3,'')::uuid,decision=$4,next_move=CASE WHEN $5 THEN now()+make_interval(secs=>cooldown_seconds) ELSE next_move END WHERE cluster_id=$1`, cluster, p.Hot, p.Standby, d, p.Automatic && (d.Operation != "" || d.Reason == "wake" || d.Reason == "standby"))
		return err
	})
}
