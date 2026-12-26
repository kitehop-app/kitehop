package discovery

import (
	"encoding/binary"
	"strings"

	dns "golang.org/x/net/dns/dnsmessage"
)

const (
	maxPacketSize = 9000 // RFC 6762 §17
	maxRecords    = 128  // questions and all three resource sections together
)

func parsePacket(buf []byte) (dns.Message, bool) {
	var m dns.Message
	if len(buf) < 12 || len(buf) > maxPacketSize {
		return m, false
	}
	count := 0
	for i := 4; i < 12; i += 2 {
		count += int(binary.BigEndian.Uint16(buf[i:]))
	}
	if count > maxRecords {
		return m, false
	}
	var p dns.Parser
	h, err := p.Start(buf)
	if err != nil || h.OpCode != 0 || h.RCode != dns.RCodeSuccess {
		return m, false
	}
	m.Header = h
	for {
		q, err := p.Question()
		if err == dns.ErrSectionDone {
			break
		}
		if err != nil {
			if p.SkipQuestion() != nil {
				return dns.Message{}, false
			}
			continue
		}
		if !m.Response && strings.HasSuffix(asciiLower(q.Name.String()), ".local.") {
			m.Questions = append(m.Questions, q)
		}
	}

	for _, section := range []struct {
		header func() (dns.ResourceHeader, error)
		skip   func() error
		dst    *[]dns.Resource
	}{
		{p.AnswerHeader, p.SkipAnswer, &m.Answers},
		{p.AuthorityHeader, p.SkipAuthority, &m.Authorities},
		{p.AdditionalHeader, p.SkipAdditional, &m.Additionals},
	} {
		for {
			hdr, err := section.header()
			if err == dns.ErrSectionDone {
				break
			}
			// Skip by wire length on the main cursor. A literal dot inside
			// a label can prevent decoding an owner or target, but does not
			// change the location of the next record.
			body := p
			if section.skip() != nil {
				return dns.Message{}, false
			}
			if err != nil || hdr.Class&^flush != dns.ClassINET {
				continue
			}
			if data := readBody(&body, hdr); data != nil {
				*section.dst = append(*section.dst, dns.Resource{Header: hdr, Body: data})
			}
		}
	}
	return m, true
}

func readBody(p *dns.Parser, h dns.ResourceHeader) dns.ResourceBody {
	name := h.Name.String()
	switch h.Type {
	case dns.TypePTR:
		if asciiLower(name) == serviceName && h.Length >= 2 {
			if r, err := p.PTRResource(); err == nil {
				return &r
			}
		}
	case dns.TypeSRV:
		if instanceName(name) != "" && h.Length >= 8 {
			if r, err := p.SRVResource(); err == nil {
				return &r
			}
		}
	case dns.TypeTXT:
		if instanceName(name) != "" {
			if r, err := p.TXTResource(); err == nil {
				return &r
			}
		}
	case dns.TypeA:
		if h.Length == 4 && strings.HasSuffix(asciiLower(name), ".local.") {
			if r, err := p.AResource(); err == nil {
				return &r
			}
		}
	case dns.TypeAAAA:
		if h.Length == 16 && strings.HasSuffix(asciiLower(name), ".local.") {
			if r, err := p.AAAAResource(); err == nil {
				return &r
			}
		}
	}
	return nil
}
