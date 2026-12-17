package httpapi

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The life of a KG over REST (ADR-0254): making an empty KG, asking for its deletion and approving it, and moving it to the hash key of the installation as a job.
// KGAdmin is what the routes need of the server that holds the stores; the routes judge the role, read the request and say the answer.

// KGAdmin is the service of the KG lifecycle. Nil means the store of the server keeps none of it (memory, file).
type KGAdmin interface {
	// CreateKG makes an empty KG that a run or a trial can use at once.
	CreateKG(ctx context.Context, in KGCreate) (graph.KG, error)
	// HashKey says which generation of the hash key the KG has and whether it should move.
	HashKey(ctx context.Context, kg graph.KGID) (KGHashKey, error)
	// DeleteRefusal is why the request to delete the KG would be refused now (a run that is not over, a request that is open), nil when it would not. RequestDeletion
	// judges by it.
	DeleteRefusal(ctx context.Context, kg graph.KG) error
	// RekeyRefusal is why the job that moves the KG to the hash key would be refused now (a run that is not over, a job that runs), nil when it would not. StartRekey judges
	// by it.
	RekeyRefusal(ctx context.Context, kg graph.KG) error
	// ApprovalRefusal is why the approval that meets the need would not start the deletion now (a run of the KG that is not over), nil when it would. ApproveDeletion
	// judges by it.
	ApprovalRefusal(ctx context.Context, no int64) error
	// RequestDeletion keeps the request to delete a KG; a KG with a request open is a conflict.
	RequestDeletion(ctx context.Context, kg graph.KG, by, reason string) (KGDeletion, error)
	// OpenDeletion is the request of a KG that is not over, and false when there is none.
	OpenDeletion(ctx context.Context, kg graph.KGID) (KGDeletion, bool, error)
	Deletion(ctx context.Context, no int64) (KGDeletion, error)
	Deletions(ctx context.Context, state string, before int64, limit int) ([]KGDeletion, error)
	// ApproveDeletion keeps the approvals of a request that waits; when execute is true the deletion starts in the background.
	ApproveDeletion(ctx context.Context, no int64, approvals []definitions.Approval, solo, execute bool) (KGDeletion, error)
	CancelDeletion(ctx context.Context, no int64) (KGDeletion, error)
	// RetryDeletion takes up a deletion that failed (its approvals stay) and starts it again in the background. With leaveGraphCopy the KG is deleted even when the copy in
	// a graph store cannot be removed; the copy then stays and the request names it.
	RetryDeletion(ctx context.Context, no int64, leaveGraphCopy bool) (KGDeletion, error)
	// StartRekey starts the job that moves the KG to the hash key of the installation.
	StartRekey(ctx context.Context, kg graph.KG, by string) (KGRekey, error)
	Rekey(ctx context.Context, kg graph.KGID, no int64) (KGRekey, error)
	Rekeys(ctx context.Context, kg graph.KGID, before int64, limit int) ([]KGRekey, error)
	CancelRekey(ctx context.Context, kg graph.KGID, no int64) (KGRekey, error)
}

// KGCreate is what makes a KG.
type KGCreate struct {
	Name string
	Role graph.Role
}

// KGHashKey is the generation of the hash key of a KG.
type KGHashKey struct {
	Generation int
	// NeedsRekey is true for a KG that has rows hashed with the fixed key of the first generation.
	NeedsRekey bool
}

// KGDeletion is a request to delete a KG.
type KGDeletion struct {
	No          int64
	KG          string
	KGName      string
	State       string
	RequestedBy string
	Reason      string
	RequestedAt time.Time
	ContentHash string
	Approvals   []definitions.Approval
	Solo        bool
	EndedAt     *time.Time
	ErrorCode   string
	ErrorText   string
	// GraphCopy says what became of the copy in a graph store: "" while it is not known, none, removed, left or not_removed. GraphName names the copy.
	GraphCopy string
	GraphName string
}

// KGRekey is a job that moves a KG to the hash key of the installation.
type KGRekey struct {
	No          int64
	KG          string
	State       string
	RequestedBy string
	RequestedAt time.Time
	EndedAt     *time.Time
	CancelAsked bool
	Objects     int64
	Links       int64
	SealedNo    int64
	Already     bool
	ErrorCode   string
	ErrorText   string
}

// DeletionContentHash is what the approvals of a deletion are given for: the KG as it was named when the request was made.
func DeletionContentHash(kgID, name string) string {
	return kernel.HashBytes([]byte("kg-deletion\x00" + kgID + "\x00" + name)).String()
}

// FixedConflict is a conflict of the lifecycle service that says its own fix: the answer carries it in place of the general fix of a conflict.
type FixedConflict struct {
	Fix string
	err error
}

// NewFixedConflict is the conflict with the words of the error and the fix.
func NewFixedConflict(fix, format string, args ...any) *FixedConflict {
	return &FixedConflict{Fix: fix, err: kernel.Errorf(kernel.CodeConflict, format, args...)}
}

func (e *FixedConflict) Error() string { return e.err.Error() }
func (e *FixedConflict) Unwrap() error { return e.err }
