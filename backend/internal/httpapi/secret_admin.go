package httpapi

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// The administration of the secrets of the sources (REQ-475). A secret is put in, given a new version, retired by version, bound to the
// sources and addresses it may be used for, and deleted. No call here gives a value back: what is read is the meta information, which holds
// no value, and a value that is sent is kept by the service and is in no answer, no log line and no error text (REQ-210, REQ-497).

// SecretAdmin is what the routes need of the service that holds the secret store.
type SecretAdmin interface {
	List(ctx context.Context) ([]SecretInfo, error)
	Get(ctx context.Context, id string) (SecretInfo, error)
	Create(ctx context.Context, in SecretCreate) (SecretInfo, error)
	// AddVersion gives the secret its next version. A positive current is the version the caller saw as the one in use: a secret that has
	// moved on is a SecretStale.
	AddVersion(ctx context.Context, id string, fields map[string]string, current int) (SecretInfo, error)
	// RetireVersion retires one version; the last version that is in use of a secret that a source refers to cannot be retired.
	RetireVersion(ctx context.Context, id string, version int) (SecretInfo, error)
	// Change replaces the scope and the allowed addresses it is given (nil leaves one as it is).
	Change(ctx context.Context, id string, c SecretChange) (SecretInfo, error)
	// Delete removes a secret that no source refers to.
	Delete(ctx context.Context, id string) error
}

// SecretInfo is a secret without a value.
type SecretInfo struct {
	ID, Kind     string
	FieldNames   []string
	Version      int // the version that is in use; 0 when every version is retired
	Versions     []SecretVersion
	CreatedAt    time.Time
	Scope        []string
	AllowedHosts []SecretHost
}

// SecretVersion is one version of a secret by when it was made and retired.
type SecretVersion struct {
	Version   int
	CreatedAt time.Time
	RetiredAt time.Time
}

// SecretHost is an address a secret may be used for.
type SecretHost struct {
	Host string
	Port int
}

// SecretCreate is a new secret with its first version. Fields hold the values; nothing that holds them is logged.
type SecretCreate struct {
	ID, Kind     string
	Fields       map[string]string
	Scope        []string
	AllowedHosts []SecretHost
}

// SecretChange is a change of what a secret may be used for.
type SecretChange struct {
	Scope        *[]string
	AllowedHosts *[]SecretHost
}

// The refusals of the secret service, which the routes turn into the codes of the contract. None holds a value.
type (
	// SecretMissing is a secret (or a version of it) that is not there; a secret of a receiving webhook is not one of these.
	SecretMissing struct {
		ID      string
		Version int
	}
	// SecretExists is a new secret whose id is taken.
	SecretExists struct{ ID string }
	// SecretReferenced is a deletion or retirement of what sources refer to.
	SecretReferenced struct {
		ID      string
		Sources []string
	}
	// SecretStale is a new version asked for on a version that is no longer the one in use.
	SecretStale struct {
		ID      string
		Current int
	}
	// SecretRetired is a version that is retired already.
	SecretRetired struct {
		ID      string
		Version int
	}
	// SecretInvalid is a request the store refuses: Pointer is where in the body, Reason the closed word for it (never a value).
	SecretInvalid struct{ Pointer, Reason string }
	// SecretUnavailable is a store that cannot be used now: the key is not there or does not fit, or another praxium holds the folder.
	SecretUnavailable struct{ Reason string }
)

func (e *SecretMissing) Error() string {
	if e.Version > 0 {
		return fmt.Sprintf("the secret %s has no version %d", e.ID, e.Version)
	}
	return "no secret " + e.ID
}
func (e *SecretExists) Error() string { return "there is already a secret " + e.ID }
func (e *SecretReferenced) Error() string {
	return fmt.Sprintf("the secret %s is referred to by %s", e.ID, strings.Join(e.Sources, ", "))
}
func (e *SecretStale) Error() string {
	return fmt.Sprintf("the secret %s is at version %d now", e.ID, e.Current)
}
func (e *SecretRetired) Error() string {
	return fmt.Sprintf("version %d of the secret %s is retired", e.Version, e.ID)
}
func (e *SecretInvalid) Error() string     { return e.Pointer + ": " + e.Reason }
func (e *SecretUnavailable) Error() string { return e.Reason }
