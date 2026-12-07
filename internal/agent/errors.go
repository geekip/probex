package agent

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"probex/internal/protocol"
)

func connectionError(err error) error {
	var unknown x509.UnknownAuthorityError
	if errors.As(err, &unknown) {
		return fmt.Errorf("server certificate is not trusted; configure ca_file with the issuing CA or install it in the system trust store: %w", err)
	}
	var hostname x509.HostnameError
	if errors.As(err, &hostname) {
		return fmt.Errorf("server address does not match certificate SANs; use a server address covered by the certificate: %w", err)
	}
	var invalid x509.CertificateInvalidError
	if errors.As(err, &invalid) && invalid.Reason == x509.Expired {
		return fmt.Errorf("CA verification failed: certificate expired or not yet valid; check device time and renew the certificate: %w", err)
	}
	var certificate *tls.CertificateVerificationError
	if errors.As(err, &certificate) {
		return fmt.Errorf("CA verification failed; check the CA, certificate chain and device time: %w", err)
	}
	var record tls.RecordHeaderError
	if errors.As(err, &record) || errors.Is(err, http.ErrSchemeMismatch) {
		return fmt.Errorf("server endpoint does not provide TLS: check the port and whether TLS is enabled there: %w", err)
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return fmt.Errorf("server DNS lookup failed; check the configured hostname and DNS configuration: %w", err)
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return fmt.Errorf("server connection timed out; check the address, port and firewall: %w", err)
	}
	var dial *net.OpError
	if errors.As(err, &dial) && dial.Op == "dial" {
		return fmt.Errorf("server connection failed; check server, the listening address and firewall: %w", err)
	}
	return err
}

func nativeFailure(reply protocol.Message) error {
	err := errors.New(registrationHint(reply.Error))
	if reply.Code == "internal" || reply.Code == "unavailable" {
		return err
	}
	return &permanentError{err}
}

func registrationHint(message string) string {
	switch message {
	case "registration disabled":
		message += "; the server does not allow self-registration; request a node token from the administrator"
	case "node name already exists":
		message += "; ask the administrator for a node token"
	case "invalid node name":
		message += "; use 1–64 bytes containing only letters, digits, hyphens, underscores or dots"
	case "invalid node identity":
		message += "; check the configured token or request a new one"
	case "node not registered", "node not found":
		message += "; request a new token from this server"
	case "":
		message = "request rejected; check the server URL, registration policy and credentials"
	}
	return message
}
