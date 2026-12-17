// Package selfsign은 로컬 프로브 서버용 자체 서명 인증서를 만듭니다.
//
// 프로브 서버는 우리 기기에서만 도는 계측 장비이므로 공인 인증서가 필요 없습니다.
// 다만 TLS로 떠 있어야 합니다 — 측정하려는 대상 자체가 TLS 핸드셰이크라서
// 평문 HTTP로는 잴 것이 없기 때문입니다.
package selfsign

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Certificate는 hosts에 대해 유효한 자체 서명 인증서를 새로 만듭니다.
// hosts에는 DNS 이름과 IP를 섞어 넣을 수 있습니다(예: "localhost", "127.0.0.1").
func Certificate(hosts ...string) (tls.Certificate, error) {
	if len(hosts) == 0 {
		hosts = []string{"localhost", "127.0.0.1", "::1"}
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}

	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "unkongnown probe"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(1, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}

	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}

	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}

	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  key,
		Leaf:        leaf,
	}, nil
}

// LoadOrCreate는 인증서를 파일에서 읽고, 없거나 만료가 임박했으면 새로
// 만들어 저장합니다.
//
// 인증서를 유지하는 이유는 브라우저 경고 때문입니다. 실행할 때마다 새
// 인증서를 만들면 매번 경고가 뜨고, 사용자가 통과할 때 재이동이 일어나
// Cache-Control: max-age=0 헤더가 붙습니다. 그러면 기준선이 "새로고침한
// 요청"이 되어 평범한 이동과 비교할 수 없게 됩니다.
//
// 같은 인증서를 계속 쓰면 브라우저가 예외를 기억해 경고가 한 번만 뜹니다.
func LoadOrCreate(path string, hosts ...string) (tls.Certificate, error) {
	if cert, err := load(path); err == nil {
		return cert, nil
	}

	cert, err := Certificate(hosts...)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := save(path, cert); err != nil {
		// 저장에 실패해도 인증서 자체는 쓸 수 있습니다.
		// 다음 실행에서 경고가 다시 뜰 뿐입니다.
		return cert, nil
	}
	return cert, nil
}

func load(path string) (tls.Certificate, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return tls.Certificate{}, err
	}

	var certDER, keyDER []byte
	for {
		var block *pem.Block
		block, b = pem.Decode(b)
		if block == nil {
			break
		}
		switch block.Type {
		case "CERTIFICATE":
			certDER = block.Bytes
		case "EC PRIVATE KEY":
			keyDER = block.Bytes
		}
	}
	if certDER == nil || keyDER == nil {
		return tls.Certificate{}, errors.New("selfsign: 인증서 파일이 불완전함")
	}

	leaf, err := x509.ParseCertificate(certDER)
	if err != nil {
		return tls.Certificate{}, err
	}
	// 만료가 하루 안이면 새로 만들게 합니다.
	if time.Now().Add(24 * time.Hour).After(leaf.NotAfter) {
		return tls.Certificate{}, errors.New("selfsign: 인증서 만료 임박")
	}

	key, err := x509.ParseECPrivateKey(keyDER)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{
		Certificate: [][]byte{certDER},
		PrivateKey:  key,
		Leaf:        leaf,
	}, nil
}

func save(path string, cert tls.Certificate) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	key, ok := cert.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return errors.New("selfsign: ECDSA 키가 아님")
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	if err := pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}); err != nil {
		return err
	}
	if err := pem.Encode(&buf, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}); err != nil {
		return err
	}

	// 개인키가 들어 있으므로 소유자만 읽게 합니다.
	return os.WriteFile(path, buf.Bytes(), 0o600)
}

// DefaultCertPath는 프로브 인증서를 보관할 기본 경로입니다.
func DefaultCertPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "unkongnown-probe-cert.pem")
	}
	return filepath.Join(dir, "unkongnown", "probe-cert.pem")
}
