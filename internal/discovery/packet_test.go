package discovery

import (
	"bytes"
	"testing"

	dns "golang.org/x/net/dns/dnsmessage"
)

func TestPacketBounds(t *testing.T) {
	r := register(8000)
	buf := packed(t, r.response(prefixes("192.168.1.2/24", "fe80::1/64"), ttl))
	for i := range len(buf) {
		if _, ok := parsePacket(buf[:i]); ok {
			t.Fatalf("accepted truncated packet at length %d/%d", i, len(buf))
		}
	}
	buf = append(buf, make([]byte, 9000-len(buf))...)
	if _, ok := parsePacket(buf); !ok {
		t.Fatal("rejected a 9000-byte datagram")
	}
	if _, ok := parsePacket(append(buf, 0)); ok {
		t.Fatal("accepted oversized datagram")
	}
	m := r.probe(nil)
	for len(m.Questions)+len(m.Authorities) < maxRecords {
		m.Questions = append(m.Questions, question(serviceName, dns.TypePTR))
	}
	if _, ok := parsePacket(packed(t, m)); !ok {
		t.Fatal("rejected packet at record limit")
	}
	m.Additionals = r.records(nil, ttl)[:1]
	if _, ok := parsePacket(packed(t, m)); ok {
		t.Fatal("ignored records outside the answer section")
	}
}

func TestSkipDottedLabelsAndUnrelatedRecords(t *testing.T) {
	good := register(8000)
	bad := registration{"bad-dot", "bad-dot.local.", 8001}
	other := dns.Resource{
		Header: dns.ResourceHeader{Name: dns.MustNewName("_other._tcp.local."), Class: dns.ClassINET},
		Body:   &dns.PTRResource{PTR: dns.MustNewName("other._other._tcp.local.")},
	}
	m := good.response(prefixes("192.168.1.2/24"), ttl)
	m.Answers = append(append(bad.records(nil, ttl), other), m.Answers...)
	// Replace a byte without changing label lengths or compression offsets.
	dotted := func(m dns.Message) []byte {
		return bytes.ReplaceAll(packed(t, m), []byte("bad-dot"), []byte("bad.dot"))
	}
	got := decoded(t, dotted(m))
	if len(got.Answers) != 4 || got.Answers[0].Body.(*dns.PTRResource).PTR.String() != good.name() {
		t.Fatalf("valid sibling records not preserved: %+v", got.Answers)
	}
	q := dns.Message{Questions: []dns.Question{question(bad.name(), dns.TypeALL), question(serviceName, dns.TypePTR)}}
	if got := decoded(t, dotted(q)); len(got.Questions) != 1 || !good.requested(got) {
		t.Fatalf("lost valid question: %+v", got.Questions)
	}
}
