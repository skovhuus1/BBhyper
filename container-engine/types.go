package container

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"virtualization-platform/compute-engine"
)

const (
	Root            = "/var/lib/bbhyper-lxc"
	TemplateDir     = "/var/lib/bbhyper/container-templates"
	InventoryPrefix = "bbhyper/"
	poolStart       = 16777216
	slotSize        = 65536
	slots           = 64
)

type Action string

const (
	Create Action = "create"
	Clone  Action = "clone"
	Start  Action = "start"
	Stop   Action = "stop"
	Freeze Action = "freeze"
	Thaw   Action = "thaw"
	Delete Action = "delete"
)

func (a Action) Provisions() bool { return a == Create || a == Clone }

func (a Action) ResultState() string {
	switch a {
	case Create, Clone, Stop:
		return "stopped"
	case Start, Thaw:
		return "running"
	case Freeze:
		return "suspended"
	case Delete:
		return "removed"
	default:
		return ""
	}
}

var (
	ErrInvalid     = errors.New("invalid container operation")
	ErrConflict    = errors.New("container operation identifier is already in use")
	ErrName        = errors.New("the entered name does not match the container")
	ErrNotFound    = errors.New("BBHyper-managed container was not found")
	ErrState       = errors.New("container state does not permit the requested action")
	ErrTemplate    = errors.New("container template was not found or is unsafe")
	ErrUnavailable = errors.New("BBHyper LXC runtime is unavailable")
	ErrUnknown     = errors.New("container operation could not be verified")
	ErrCapacity    = errors.New("all BBHyper container identity ranges are allocated")
	ErrPrivilege   = errors.New("container privilege mode changed")
)

type Request struct {
	Action     Action `json:"action"`
	Name       string `json:"name,omitempty"`
	Template   string `json:"template,omitempty"`
	Source     string `json:"source,omitempty"`
	Privileged bool   `json:"privileged,omitempty"`
	Confirmed  bool   `json:"confirmed,omitempty"`
}

var templateKey = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func ValidTemplate(key string) bool { return templateKey.MatchString(key) }

func validName(name string) bool {
	return name != "" && len(name) <= 160 && strings.TrimSpace(name) == name &&
		utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) == -1
}

func (request Request) Valid(id string) bool {
	if !compute.ValidID(id) {
		return false
	}
	switch request.Action {
	case Create:
		return validName(request.Name) && templateKey.MatchString(request.Template) &&
			request.Source == "" && request.Confirmed == request.Privileged
	case Clone:
		return validName(request.Name) && request.Template == "" && compute.ValidID(request.Source) &&
			request.Source != id && request.Confirmed == request.Privileged
	case Delete:
		return validName(request.Name) && request.Confirmed && request.Template == "" && request.Source == "" && !request.Privileged
	case Start, Stop, Freeze, Thaw:
		return request.Name == "" && request.Template == "" && request.Source == "" && !request.Privileged && !request.Confirmed
	default:
		return false
	}
}

type Definition struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Privileged bool   `json:"privileged"`
	Slot       int    `json:"slot"`
	Version    int    `json:"version"`
}

func (d Definition) valid(id string) bool {
	return compute.ValidID(id) && d.ID == id && validName(d.Name) && d.Version == 1 &&
		((d.Privileged && d.Slot == -1) || (!d.Privileged && d.Slot >= 0 && d.Slot < slots))
}

func (d Definition) rangeStart() int {
	return poolStart + d.Slot*slotSize
}

type Result struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

type Status struct {
	Definition
	State string `json:"state"`
}
