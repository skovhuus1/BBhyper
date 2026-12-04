package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"virtualization-platform/backup-engine"
)

func runBackupRetention(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute backup retention <preview|apply|protect|collect> [options]")
	}
	command := args[0]
	flags := flag.NewFlagSet("backup retention "+command, flag.ContinueOnError)
	path := flags.String("repository", "", "Absolute path to the private backup repository")
	var policy backup.RetentionPolicy
	var planFile, pointID, digest, hold, protected string
	var asOf time.Time
	switch command {
	case "preview":
		flags.StringVar(&policy.VMID, "vm-id", "", "Apply the policy to one VM UUID")
		flags.Func("as-of", "RFC3339 time for this preview (default now)", func(raw string) error {
			var err error
			asOf, err = time.Parse(time.RFC3339Nano, raw)
			return err
		})
		addRetentionCount(flags, "keep-last", "Number of newest backups to keep per VM", &policy.KeepLast)
		addRetentionCount(flags, "keep-hourly", "Number of occupied UTC hours to keep per VM", &policy.KeepHourly)
		addRetentionCount(flags, "keep-daily", "Number of occupied UTC days to keep per VM", &policy.KeepDaily)
		addRetentionCount(flags, "keep-weekly", "Number of occupied UTC weeks to keep per VM", &policy.KeepWeekly)
		addRetentionCount(flags, "keep-monthly", "Number of occupied UTC months to keep per VM", &policy.KeepMonthly)
		addRetentionCount(flags, "keep-yearly", "Number of occupied UTC years to keep per VM", &policy.KeepYearly)
	case "apply":
		flags.StringVar(&planFile, "plan-file", "", "JSON preview approved for expiration")
	case "protect":
		flags.StringVar(&pointID, "id", "", "Recovery point UUID")
		flags.StringVar(&digest, "expect-manifest", "", "Recorded recovery point SHA-256")
		flags.StringVar(&hold, "manual-hold", "", "Set the manual hold to on or off")
		flags.StringVar(&protected, "protected", "", "Set protection to on or off")
	case "collect":
	default:
		return fmt.Errorf("unknown backup retention command %q", command)
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *path == "" {
		return errors.New("provide an absolute repository path and valid retention options")
	}
	repository, err := backup.OpenRepository(*path)
	if err != nil {
		return err
	}
	defer repository.Close()
	output := json.NewEncoder(os.Stdout)
	switch command {
	case "preview":
		if asOf.IsZero() {
			asOf = time.Now()
		}
		plan, err := repository.PlanRetention(ctx, policy, asOf)
		if err != nil {
			return err
		}
		return output.Encode(plan)
	case "apply":
		plan, err := loadApprovedRetentionPlan(planFile)
		if err != nil {
			return err
		}
		result, err := repository.ApplyRetention(ctx, plan.Policy, plan.AsOf, plan.ID)
		if err != nil {
			return err
		}
		return output.Encode(result)
	case "protect":
		if (hold != "on" && hold != "off") || (protected != "on" && protected != "off") {
			return errors.New("provide both --manual-hold and --protected as on or off")
		}
		protection := backup.RetentionProtection{ManualHold: hold == "on", Protected: protected == "on"}
		if err := repository.SetRetentionProtection(ctx, pointID, digest, protection); err != nil {
			return err
		}
		return output.Encode(protection)
	case "collect":
		result, err := repository.CollectUnreferencedChunks(ctx)
		if err != nil {
			return err
		}
		return output.Encode(result)
	}
	return flag.ErrHelp
}

func addRetentionCount(flags *flag.FlagSet, name, help string, destination *uint16) {
	flags.Func(name, help, func(raw string) error {
		value, err := strconv.ParseUint(raw, 10, 16)
		if err == nil {
			*destination = uint16(value)
		}
		return err
	})
}

func loadApprovedRetentionPlan(path string) (backup.RetentionPlan, error) {
	var plan backup.RetentionPlan
	if path == "" {
		return plan, errors.New("provide the approved JSON preview with --plan-file")
	}
	file, err := os.Open(path)
	if err != nil {
		return plan, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&plan); err != nil {
		return plan, fmt.Errorf("read retention preview: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF || !plan.ValidApproval() {
		return plan, errors.New("the retention preview is invalid or has been modified")
	}
	return plan, nil
}
