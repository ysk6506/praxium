package egress

import (
	"context"
	"strings"
	"testing"
)

// [REQ-1337]
// A dial for a message broker goes only to the addresses the definition lists: any other address a broker names (they tell a client the others) is refused as
// one the definition does not list, before any lookup or connection, and the error holds no address.
func TestBrokerDialRefusesAnAddressThatIsNotListed(t *testing.T) {
	d, seen := dtDialer(t, Config{Resolver: &dtResolver{answers: nil}}, nil)
	dial, err := d.BrokerDial("", []string{"kafka-1.example.test:9093"})
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"kafka-2.example.test:9093", "kafka-1.example.test:9094", "93.184.216.34:9093", "kafka-1.example.test", ""} {
		_, err := dial(context.Background(), "tcp", addr)
		e := dtKind(t, err)
		if e.Kind != KindPolicy {
			t.Errorf("%q: %v", addr, err)
		}
		if addr != "" && strings.Contains(err.Error(), "9094") {
			t.Errorf("%q: the error names the address: %v", addr, err)
		}
	}
	if len(*seen) != 0 {
		t.Errorf("a refused address was dialed: %v", *seen)
	}
	if _, err := d.BrokerDial("not a certificate", nil); err == nil {
		t.Error("a CA that is no certificate is accepted")
	}
}
