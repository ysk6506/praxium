package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The -credential flag of `praxium ingest run` (REQ-441, ADR-0200): for a run of a source that is not a file source with no secret store, the value of a
// field of a secret the source names is read from a file, <secret id>.<field>=<file>. The value never comes as an argument, and no message here repeats the
// text of the flag, since a value given by mistake would be repeated with it.

// credentialArg is one -credential: the field of the secret and the file that holds its value.
type credentialArg struct{ secretID, field, path string }

// credentialList is the repeated -credential.
type credentialList []credentialArg

func (l *credentialList) String() string { return fmt.Sprintf("%d credential files", len(*l)) }

// Set reads one -credential: <secret id>.<field>=<file>. The secret id ends at the last dot, as no field name has one.
func (l *credentialList) Set(v string) error {
	bad := kernel.Errorf(kernel.CodeInvalidValue, "a -credential is not <secret id>.<field>=<file>: it wants the id of a secret the source names, a dot, the name of a field (%s), "+
		"an equals sign and the name of a file that holds the value, never the value itself", strings.Join(knownFieldNames, ", "))
	name, path, ok := strings.Cut(v, "=")
	if !ok || path == "" {
		return bad
	}
	dot := strings.LastIndex(name, ".")
	if dot <= 0 || !isKnownFieldName(name[dot+1:]) {
		return bad
	}
	*l = append(*l, credentialArg{secretID: name[:dot], field: name[dot+1:], path: path})
	return nil
}

// credentialKinds are the kinds of secret a set of fields makes: the token, or the user name and the password.
func credentialKind(fields map[string]string) (secrets.Kind, error) {
	switch {
	case len(fields) == 1 && fields["token"] != "":
		return secrets.KindToken, nil
	case len(fields) == 2 && fields["username"] != "" && fields["password"] != "":
		return secrets.KindPassword, nil
	}
	return "", kernel.Errorf(kernel.CodeInvalidValue, "-credential: a secret is given by its token, or by its username and its password, with every field of the kind and no other")
}

// credentialSecret is a secret of the run, read from its files.
type credentialSecret struct {
	id     string
	kind   secrets.Kind
	fields secrets.Fields
}

// read reads the files of the credentials and checks them against the source: every secret the source names is given, and no other is. The values are
// kept in the returned secrets and nowhere else.
func (l credentialList) read(src ingest.Source) ([]credentialSecret, error) {
	named := secretIDsOf(src)
	byID := map[string]map[string]string{}
	var order []string
	for _, a := range l {
		if !slices.Contains(named, a.secretID) {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "-credential names a secret that source %s does not use; the secrets it uses are: %s", src.ID, joinOrNone(named))
		}
		if byID[a.secretID] == nil {
			byID[a.secretID] = map[string]string{}
			order = append(order, a.secretID)
		}
		if _, dup := byID[a.secretID][a.field]; dup {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "-credential %s.%s is given twice", a.secretID, a.field)
		}
		raw, err := readFileChecked(a.path, maxSecretValueRead, false, "the file of -credential "+a.secretID+"."+a.field)
		if err != nil {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "-credential %s.%s: the file cannot be opened or read; it wants the name of a file that holds the value, never the value itself", a.secretID, a.field)
		}
		byID[a.secretID][a.field] = trimLineBreak(string(raw))
		zero(raw)
	}
	var out []credentialSecret
	for _, id := range order {
		kind, err := credentialKind(byID[id])
		if err != nil {
			return nil, err
		}
		names, _ := secrets.FieldNames(kind)
		if err := checkValueTexts(byID[id], names); err != nil {
			return nil, err
		}
		out = append(out, credentialSecret{id: id, kind: kind, fields: secrets.NewFields(byID[id])})
	}
	for _, id := range named {
		if byID[id] == nil {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "source %s uses the secret %s, and a run of the command line has no secret store: give its fields with -credential %s.<field>=<file>", src.ID, id, id)
		}
	}
	return out, nil
}

func joinOrNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}
