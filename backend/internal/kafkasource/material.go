package kafkasource

import (
	"context"
	"errors"

	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// material is what a session signs in and verifies the brokers with. It is made when a session starts, from secrets opened for the addresses of the
// brokers, and it lives as long as the client does.
type material struct {
	caPEM string
	mech  sasl.Mechanism
}

// failure is an error of this package: it carries a reason code of ingest.KafkaReason* and no word of a broker, an address or a secret.
type failure struct{ reason string }

func (f *failure) Error() string { return "kafka source: " + f.reason }

func reasonOf(err error) string {
	var f *failure
	if errors.As(err, &f) {
		return f.reason
	}
	return ingest.KafkaReasonUnknown
}

// material opens the secrets the source names, once for every address in its list of brokers (the secret has to be allowed for each of them: the
// consumer signs in to any broker that is listed), and makes what the client needs of them. A secret that is not there, not allowed or of the wrong kind
// is a failure with the reason secret_unusable and no more.
func (c *consumer) material(ctx context.Context) (material, error) {
	k := c.src.Kafka
	var m material
	if k.TLS != nil && k.TLS.CA != nil {
		vals, err := c.reveal(ctx, k.TLS.CA.SecretID, secrets.KindCertificate, "ca_pem")
		if err != nil {
			return material{}, err
		}
		m.caPEM = vals[0]
	}
	if k.SASL != nil {
		vals, err := c.reveal(ctx, k.SASL.Credential.SecretID, secrets.KindPassword, "username", "password")
		if err != nil {
			return material{}, err
		}
		user, pass := vals[0], vals[1]
		switch k.SASL.Mechanism {
		case ingest.SASLPlain:
			m.mech = plain.Auth{User: user, Pass: pass}.AsMechanism()
		case ingest.SASLScramSHA256:
			m.mech = scram.Auth{User: user, Pass: pass}.AsSha256Mechanism()
		case ingest.SASLScramSHA512:
			m.mech = scram.Auth{User: user, Pass: pass}.AsSha512Mechanism()
		}
	}
	return m, nil
}

// reveal is the one place of this package that reads the value of a secret. It opens the secret for each broker and gives the values of the first open; the
// others are opened to know that the secret is allowed for their address, and closed.
func (c *consumer) reveal(ctx context.Context, id string, kind secrets.Kind, fields ...string) ([]string, error) {
	if c.secrets == nil {
		return nil, &failure{ingest.KafkaReasonSecret}
	}
	var out []string
	for _, b := range c.src.Kafka.Brokers {
		host, port, ok := ingest.SplitBroker(b)
		if !ok {
			return nil, &failure{ingest.KafkaReasonSecret}
		}
		opened, err := c.secrets.Open(ctx, id, secrets.Use{SourceID: c.src.ID, Host: host, Port: port, Purpose: secrets.PurposeRun})
		if err != nil {
			return nil, &failure{ingest.KafkaReasonSecret}
		}
		if out == nil {
			if opened.Kind() != kind {
				opened.Close()
				return nil, &failure{ingest.KafkaReasonSecret}
			}
			for _, f := range fields {
				v, ok := opened.Value(f)
				text := ""
				if ok {
					text = v.Reveal()
				}
				if text == "" {
					opened.Close()
					return nil, &failure{ingest.KafkaReasonSecret}
				}
				out = append(out, text)
			}
		}
		opened.Close()
	}
	return out, nil
}
