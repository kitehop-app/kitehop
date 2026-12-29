package link

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/kitehop-app/kitehop/internal/record"
	"github.com/kitehop-app/kitehop/internal/wire"
)

func certificate(key *record.Key) (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial.Add(serial, big.NewInt(1)),
		NotBefore:    now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0),
		SignatureAlgorithm: x509.ECDSAWithSHA256, KeyUsage: x509.KeyUsageDigitalSignature,
	}
	signer := key.Signer()
	der, err := x509.CreateCertificate(rand.Reader, template, template, signer.Public(), signer)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: signer}, nil
}

var errALPN = errors.New("link: incompatible protocol or connection purpose")

func verifyPeer(cs tls.ConnectionState) error {
	if !wire.Purpose(cs.NegotiatedProtocol).Valid() {
		return errALPN
	}
	if cs.DidResume || len(cs.PeerCertificates) != 1 {
		return errors.New("link: expected one device certificate")
	}
	cert := cs.PeerCertificates[0]
	if cert.Version != 3 || cert.SerialNumber.Sign() <= 0 || cert.SignatureAlgorithm != x509.ECDSAWithSHA256 ||
		!bytes.Equal(cert.RawSubject, cert.RawIssuer) || cert.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return errors.New("link: invalid device certificate")
	}
	if _, err := record.DeviceID(cert.RawSubjectPublicKeyInfo); err != nil {
		return err
	}
	return cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature)
}

func (m *Manager) protocols(purpose wire.Purpose) []string {
	// One capability gate for all four purposes. A successful v2 admission
	// must imply that the very same installation can serve v2 data.
	scoped := m.cfg.Chats != nil && m.cfg.Relay != nil && m.cfg.Clipboard != nil
	var protos []string
	for _, p := range []wire.Purpose{wire.Sync, wire.File, wire.Pair, wire.Result} {
		if purpose != "" && purpose != p {
			continue
		}
		if scoped || m.cfg.Store == nil && m.cfg.EnrollScoped && (p == wire.Pair || p == wire.Result) {
			if p == wire.Sync {
				protos = append(protos, string(wire.SyncDeparture))
			}
			v := map[wire.Purpose]wire.Purpose{wire.Sync: wire.SyncChats, wire.File: wire.FileHistory, wire.Pair: wire.PairHistory, wire.Result: wire.ResultHistory}
			protos = append(protos, string(v[p]))
		}
		if p == wire.Sync && m.cfg.Relay != nil {
			if m.cfg.Clipboard != nil {
				protos = append(protos, string(wire.SyncClipboard))
			}
			protos = append(protos, string(wire.SyncRelay))
		}
		protos = append(protos, string(p))
	}
	return protos
}

func (m *Manager) tlsConfig(purpose wire.Purpose) *tls.Config {
	cfg := &tls.Config{Certificates: []tls.Certificate{m.cert}, MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, SessionTicketsDisabled: true, VerifyConnection: verifyPeer, NextProtos: m.protocols(purpose)}
	if purpose != "" {
		// VerifyConnection authenticates the device key instead of a DNS name.
		cfg.InsecureSkipVerify = true
	} else {
		cfg.ClientAuth = tls.RequireAnyClientCert
		cfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			var purpose string
			for _, offer := range hello.SupportedProtos {
				rest, ok := strings.CutPrefix(offer, "kitehop/1.")
				if !ok {
					rest, ok = strings.CutPrefix(offer, "kitehop/2.")
				}
				minor, name, _ := strings.Cut(rest, "/")
				if !ok || minor == "" || strings.Trim(minor, "0123456789") != "" || name == "" || purpose != "" && name != purpose {
					return nil, errALPN
				}
				purpose = name
			}
			if purpose == "" {
				return nil, errALPN
			}
			return nil, nil
		}
	}
	return cfg
}
