package upstream

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	utls "github.com/refraction-networking/utls"
	"net"
	"net/http"
	"sync/atomic"
)

// WorkBuddy Electron 37.10.3 / Node 22.21.1 ClientHello. Each handshake regenerates the random and SNI.
const wbHelloHex = "1603010200010001fc0303c854f6906553b059bd822f4b371c12f4cdae1e87222d6dbfca48fb42ff2f209320fcb44c58dab9ddf31b16103315da81e9464bab6d0dbd0399a3bd1c994e88c0120024130113021303c02fc02bc030c02cc027cca9cca8c009c013c00ac014009c009d002f00350100018f0000001500130000107777772e776f726b62756464792e636e00170000ff01000100000a00080006001d00170018000b00020100002300000010000b000908687474702f312e31000d00140012040308040401050308050501080606010201003300260024001d002044239314445f0af4f95ee20e11f84987c1aa212756080c7366b8f08943492356002d00020101002b00050403040303001500f3000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"

var tlsMimicEnabled atomic.Bool

func init()                 { tlsMimicEnabled.Store(true) }
func SetTLSMimic(on bool)   { tlsMimicEnabled.Store(on) }
func TLSMimicEnabled() bool { return tlsMimicEnabled.Load() }

// NewLoginTransport returns a small HTTP/1.1 transport for the side-by-side
// login flow while keeping the same WorkBuddy TLS fingerprint switch.
func NewLoginTransport() *http.Transport {
	return newTransport()
}
func dialTLSMimic(dial func(context.Context, string, string) (net.Conn, error), base **tls.Config) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		raw, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		hctx := ctx
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			var cancel context.CancelFunc
			hctx, cancel = context.WithTimeout(ctx, tlsHandshakeTimeout)
			defer cancel()
		}
		cfg := &tls.Config{}
		if base != nil && *base != nil {
			cfg = (*base).Clone()
		}
		if cfg.ServerName == "" {
			cfg.ServerName = host
		}
		if !TLSMimicEnabled() {
			c := tls.Client(raw, cfg)
			if err = c.HandshakeContext(hctx); err != nil {
				raw.Close()
				return nil, err
			}
			return c, nil
		}
		msg, err := hex.DecodeString(wbHelloHex)
		if err != nil {
			raw.Close()
			return nil, err
		}
		spec, err := (&utls.Fingerprinter{AllowBluntMimicry: true}).FingerprintClientHello(msg)
		if err != nil {
			raw.Close()
			return nil, err
		}
		u := utls.UClient(raw, &utls.Config{
			ServerName: cfg.ServerName, RootCAs: cfg.RootCAs,
			InsecureSkipVerify:          cfg.InsecureSkipVerify,
			NextProtos:                  []string{"http/1.1"},
			DynamicRecordSizingDisabled: true,
		}, utls.HelloCustom)
		if err = u.ApplyPreset(spec); err == nil {
			err = u.HandshakeContext(hctx)
		}
		if err != nil {
			raw.Close()
			return nil, fmt.Errorf("WorkBuddy TLS handshake: %w", err)
		}
		return u, nil
	}
}
