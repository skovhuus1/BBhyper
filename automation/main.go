package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/plugin"
)

func main() {
	if len(os.Args) == 1 {
		plugin.Serve(&plugin.ServeOpts{ProviderFunc: provider})
		return
	}
	if err := cli(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func cli(ctx context.Context, args []string) error {
	path := os.Getenv("BBHYPER_SESSION_FILE")
	if args[0] == "login" && len(args) == 3 {
		if st, e := os.Stdin.Stat(); e != nil || st.Mode()&os.ModeCharDevice != 0 {
			return errors.New("supply password on a protected pipe")
		}
		b, e := io.ReadAll(io.LimitReader(os.Stdin, 8193))
		if e != nil || len(b) == 0 || len(b) > 8192 {
			return errors.New("invalid password input")
		}
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		s := session{Server: args[1]}
		e = s.call(ctx, "POST", "login", map[string]string{"username": args[2], "password": strings.TrimRight(string(b), "\r\n")}, nil)
		clear(b)
		if e == nil {
			e = s.identify(ctx)
		}
		if e == nil {
			e = json.NewEncoder(f).Encode(s)
		}
		if e = errors.Join(e, f.Close()); e != nil {
			if s.csrf != "" {
				_ = s.call(ctx, "POST", "logout", nil, nil)
			}
			os.Remove(path)
		}
		return e
	}
	s, err := connect(ctx)
	if err != nil {
		return err
	}
	if args[0] == "logout" {
		if err = s.call(ctx, "POST", "logout", nil, nil); err != nil {
			return err
		}
		return os.Remove(path)
	}
	if args[0] != "policy" || len(args) != 2 {
		return errors.New("usage: login SERVER USER | logout | policy present|absent|check|check-absent|get")
	}
	var p policy
	decoder := json.NewDecoder(io.LimitReader(os.Stdin, 16385))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&p) != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("supply one policy JSON on stdin")
	}
	if args[1] == "get" {
		got, e := s.get(ctx, p.ID)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(result{Policy: got, Actor: s.actor, Organization: s.org})
	}
	switch args[1] {
	case "absent", "present", "check", "check-absent":
	default:
		return errors.New("unknown policy action")
	}
	if p.Revision < 0 {
		return errors.New("invalid policy revision")
	}
	rev := p.Revision
	if rev == 0 {
		rev = -1
	}
	r, e := s.reconcile(ctx, p, strings.HasSuffix(args[1], "absent"), strings.HasPrefix(args[1], "check"), rev)
	if e != nil {
		return e
	}
	return json.NewEncoder(os.Stdout).Encode(r)
}
func provider() *schema.Provider {
	resource := &schema.Resource{Schema: map[string]*schema.Schema{
		"policy_id":           {Type: schema.TypeString, Required: true, ForceNew: true},
		"name":                {Type: schema.TypeString, Required: true},
		"media":               {Type: schema.TypeString, Optional: true, Default: "any"},
		"minimum_free_gib":    {Type: schema.TypeInt, Optional: true, Default: 0},
		"vdev_failures":       {Type: schema.TypeInt, Optional: true, Default: 0},
		"pool_guids":          {Type: schema.TypeSet, Optional: true, Elem: &schema.Schema{Type: schema.TypeString}},
		"automatic_balancing": {Type: schema.TypeBool, Optional: true, Default: false},
		"revision":            {Type: schema.TypeInt, Computed: true},
		"organization_id":     {Type: schema.TypeString, Computed: true},
	}, Importer: &schema.ResourceImporter{StateContext: schema.ImportStatePassthroughContext}}
	resource.ReadContext = operation("read")
	resource.CreateContext = operation("create")
	resource.UpdateContext = operation("update")
	resource.DeleteContext = operation("delete")
	return &schema.Provider{ResourcesMap: map[string]*schema.Resource{"bbhyper_storage_policy": resource}}
}
func operation(mode string) func(context.Context, *schema.ResourceData, interface{}) diag.Diagnostics {
	return func(ctx context.Context, d *schema.ResourceData, _ interface{}) diag.Diagnostics {
		s, err := connect(ctx)
		if err != nil {
			return diag.FromErr(err)
		}
		if org := d.Get("organization_id").(string); org != "" && org != s.org {
			return diag.Errorf("BBHyper organization mismatch")
		}
		id := d.Id()
		if mode == "create" {
			id = d.Get("policy_id").(string)
		}
		var p *policy
		if mode == "read" {
			p, err = s.get(ctx, id)
		} else {
			var pools []string
			for _, v := range d.Get("pool_guids").(*schema.Set).List() {
				pools = append(pools, v.(string))
			}
			want := policy{ID: id, Name: d.Get("name").(string), Auto: d.Get("automatic_balancing").(bool), Requirements: requirements{
				Media: d.Get("media").(string), Free: d.Get("minimum_free_gib").(int), Failures: d.Get("vdev_failures").(int), Pools: pools}}
			rev := d.Get("revision").(int)
			if mode == "create" {
				rev = 0
			}
			r, e := s.reconcile(ctx, want, mode == "delete", false, rev)
			p, err = r.Policy, e
		}
		if err != nil {
			return diag.FromErr(err)
		}
		if p == nil {
			d.SetId("")
			return nil
		}
		d.SetId(p.ID)
		for key, v := range map[string]any{"policy_id": p.ID, "name": p.Name, "media": p.Requirements.Media, "minimum_free_gib": p.Requirements.Free, "vdev_failures": p.Requirements.Failures, "pool_guids": p.Requirements.Pools, "automatic_balancing": p.Auto, "revision": p.Revision, "organization_id": s.org} {
			if err = d.Set(key, v); err != nil {
				return diag.FromErr(err)
			}
		}
		return nil
	}
}
