package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The hash key of the installation (ADR-0244): the key the confidential values of the rows of a KG are hashed with, so that a person who reads the
// hashes cannot guess a value and check the guess. It is a file of its own, made the first time a KG that has no row yet is to be hashed, kept
// outside the database (the hashes are in the database; a key beside them would protect nothing) and read by every program that hashes: the
// service of the runs of a server and `praxium ingest run` and `praxium ingest rekey`. By default it is
// <configuration folder>/praxium/keys/<token of the installation>.hash.key, and -hash-key-file (-source-ingestion for the server) names another.
// The token is the one the database carries, so that a database restored on another server finds its key again by the same name.

const (
	hashKeyFileSuffix = ".hash.key"
	maxHashKeyFile    = 4096
)

// hashKeyPlace finds the key file of an installation: the one named, else the one of the configuration folder under the token of the installation.
type hashKeyPlace struct {
	// named is the file the person named (-hash-key-file), "" for the default place.
	named     string
	configDir func() (string, error)
	// token reads the token of the installation from the database, only when the default place is wanted.
	token func(context.Context) (string, error)
}

func (p hashKeyPlace) path(ctx context.Context) (string, error) {
	raw := p.named
	if raw == "" {
		cfg, err := p.configDir()
		if err != nil || cfg == "" {
			return "", kernel.Errorf(secrets.CodeHashKeyMissing, "this system has no user configuration folder to keep the hash key in; name the key file with -hash-key-file <file> "+
				"(in a container, the file is the secret that docs/guides/install-on-kubernetes.md, section 2, makes before the first start)")
		}
		token, err := p.token(ctx)
		if err != nil {
			return "", err
		}
		raw = filepath.Join(cfg, "praxium", "keys", token+hashKeyFileSuffix)
	}
	return normalizePath(raw)
}

// readHashKey reads a key file that only its owner may read. A file that is not there is an error that is fs.ErrNotExist.
func readHashKey(path string) (*secrets.MasterKey, error) {
	raw, err := readPrivateFile(path, maxHashKeyFile)
	if err != nil {
		if isNotExist(err) {
			return nil, err
		}
		return nil, kernel.Wrap(secrets.CodeMasterKeyInvalid, err, "the hash key file cannot be used")
	}
	defer zero(raw)
	return secrets.ParseHashKey(raw)
}

// makeHashKey makes the key file at path with the mode 0600, never over a file that is there: when another process made it first, its key is the one used.
func makeHashKey(path string, src kernel.ByteSource) (*secrets.MasterKey, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "cannot make the folder of the hash key file")
	}
	key := secrets.GenerateHashKey(src)
	made, err := putFileOnce(path, ".new-key-*", key.Encode())
	switch {
	case err != nil:
		return nil, err
	case !made:
		return readHashKey(path)
	}
	return key, nil
}

// installKeys is the key provider of the second generation: HMAC under the key of the installation, derived for each KG.
type installKeys struct{ key *secrets.MasterKey }

func (k installKeys) KeyedHash(kg graph.KGID, data []byte) (kernel.Hash, error) {
	return k.key.KeyedHash(kg.String(), data)
}

// hashKeys gives the key provider a run of a KG hashes with. It reads the generation of the KG (graph.HashKeyKeeper) at each call, so a
// KG that moves is hashed with its new key from the next run on, and it finds the key file once.
type hashKeys struct {
	keeper graph.HashKeyKeeper
	heads  interface {
		Head(ctx context.Context, kg graph.KGID) (graph.Head, error)
	}
	// kgs lists the KGs, for the check at the start of a server (tellLegacyKGs); nil where there is none
	kgs interface {
		ListKGs(ctx context.Context) ([]graph.KG, error)
	}
	place hashKeyPlace
	bytes kernel.ByteSource
	log   *slog.Logger

	mu   sync.Mutex
	key  *secrets.MasterKey
	told map[graph.KGID]bool
}

// For is the key provider of the KG, as ingestsvc.Config.KeysFor wants it. A KG that is new (nothing applied, no generation yet) is given the
// second generation, with the key file made when there is none. A KG of the first generation that has rows keeps the fixed key, which hashes as it
// always did, so an upgrade changes no hash and no run sees a change that is none; it is told once per program that the KG should move
// (`praxium ingest rekey`). A KG of the second generation needs the key file, and its absence is told with what to do.
func (h *hashKeys) For(ctx context.Context, kg graph.KGID) (graph.KeyProvider, error) {
	st, err := h.keeper.HashKeyOf(ctx, kg)
	if err != nil {
		return nil, err
	}
	if st.Gen == graph.HashKeyLegacy {
		if st, err = h.start(ctx, kg); err != nil {
			return nil, err
		}
	}
	if st.Gen == graph.HashKeyLegacy {
		h.tellLegacy(kg)
		return graph.NewLegacyKeyProvider(), nil
	}
	key, err := h.load(ctx, false)
	if err != nil {
		return nil, err
	}
	return installKeys{key: key}, nil
}

// ForTrial is the key provider of a trial ingest, which writes nothing of the KG: a KG of the second generation is hashed with the key of the
// installation, as a run of it is, and a KG of the first generation, or one with no generation yet, with the fixed key that hashes as the KG did (a new
// KG has no rows a trial compares with, and the hashes a trial makes stay in the trial). It gives the second generation to no KG and makes no key file.
func (h *hashKeys) ForTrial(ctx context.Context, kg graph.KGID) (graph.KeyProvider, error) {
	st, err := h.keeper.HashKeyOf(ctx, kg)
	if err != nil {
		return nil, err
	}
	if st.Gen == graph.HashKeyLegacy {
		return graph.NewLegacyKeyProvider(), nil
	}
	key, err := h.load(ctx, false)
	if err != nil {
		return nil, err
	}
	return installKeys{key: key}, nil
}

// start gives a new KG the second generation, after the key file is there.
func (h *hashKeys) start(ctx context.Context, kg graph.KGID) (graph.HashKeyState, error) {
	head, err := h.heads.Head(ctx, kg)
	if err != nil || head.AppliedSeq != 0 {
		return graph.HashKeyState{Gen: graph.HashKeyLegacy}, err
	}
	if _, err := h.load(ctx, true); err != nil {
		return graph.HashKeyState{}, err
	}
	return h.keeper.StartHashKey(ctx, kg)
}

// tellLegacyKGs is said once when a server starts: the KGs that have rows and are still hashed with the fixed key of the first generation, which
// stay so until an operator moves them, so that nobody goes by it without knowing. One line, with the KGs and what to do.
func (h *hashKeys) tellLegacyKGs(ctx context.Context) {
	if h.log == nil || h.kgs == nil {
		return
	}
	kgs, err := h.kgs.ListKGs(ctx)
	if err != nil {
		h.log.Warn("praxium could not list the KGs to check their hash key", slog.String("error", err.Error()))
		return
	}
	var names []string
	for _, kg := range kgs {
		st, err := h.keeper.HashKeyOf(ctx, kg.ID)
		if err != nil || st.Gen != graph.HashKeyLegacy {
			continue
		}
		if head, err := h.heads.Head(ctx, kg.ID); err == nil && head.AppliedSeq > 0 {
			names = append(names, kg.Name)
		}
	}
	if len(names) > 0 {
		h.log.Warn("KGs are hashed with the fixed key of the first generation, which anyone who has the program can use to check a guess of a confidential value: "+
			"stop their runs and move each with praxium ingest rekey -kg <name> (no value changes and no run sees a change)", slog.Any("kgs", names))
	}
}

func (h *hashKeys) tellLegacy(kg graph.KGID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.log == nil || h.told[kg] {
		return
	}
	if h.told == nil {
		h.told = map[graph.KGID]bool{}
	}
	h.told[kg] = true
	h.log.Warn("the KG is hashed with the fixed key of the first generation, which anyone who has the program can use to check a guess of a confidential value; "+
		"move it to the key of the installation with praxium ingest rekey (no value changes and no run sees a change)", slog.String("kg", kg.String()))
}

// load is the key of the installation. With create it is made when the file is not there; without, a file that is not there is an error, because
// the hashes of a KG of the second generation are not the same under another key.
func (h *hashKeys) load(ctx context.Context, create bool) (*secrets.MasterKey, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.key != nil {
		return h.key, nil
	}
	path, err := h.place.path(ctx)
	if err != nil {
		return nil, err
	}
	key, err := readHashKey(path)
	switch {
	case err == nil:
	case !isNotExist(err):
		return nil, err
	case !create:
		return nil, kernel.Errorf(secrets.CodeHashKeyMissing,
			"the hash key file %s is not there, but a KG is hashed with it; put the file back in its place or name the file the KG was made with (-hash-key-file; "+
				"on Kubernetes it is the secret praxium-hash-key, docs/guides/install-on-kubernetes.md, section 2). "+
				"A new key would hash every confidential value anew and every run would see them as changed", path)
	default:
		if key, err = makeHashKey(path, h.bytes); err != nil {
			return nil, err
		}
	}
	h.key = key
	return key, nil
}

// newHashKeys makes the key providers of the KGs of a program over the record of runs (which keeps the generation of each KG) and the store of the
// KGs (which says whether a KG has rows). named is -hash-key-file.
func newHashKeys(runs *pgingest.Store, kgs graph.Store, named string, w wiring, log *slog.Logger) *hashKeys {
	return &hashKeys{keeper: runs, heads: kgs, kgs: kgs, bytes: productBytes(), log: log,
		place: hashKeyPlace{named: named, configDir: w.userConfigDir(), token: runs.InstallToken}}
}
