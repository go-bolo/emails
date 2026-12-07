package emails

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-bolo/bolo"
	"github.com/labstack/echo/v4"
	"github.com/sirupsen/logrus"
)

// Each reproduction is converted to a protection regression in its remediation stage.
func securityContext(method, path, body string) *bolo.RequestContext {
	app := bolo.GetApp()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	}
	return bolo.NewRequestContext(&bolo.RequestContextOpts{
		App: app, EchoContext: app.GetRouter().NewContext(req, httptest.NewRecorder()),
	})
}

func TestSecurityReproduction_UnauthorizedReads(t *testing.T) {
	app := bolo.GetApp()
	template := &EmailTemplateModel{Type: "security-repro-read", Subject: "synthetic-subject"}
	if err := app.GetDB().Create(template).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.GetDB().Delete(template) })
	email := &EmailModel{Subject: "synthetic-subject", From: "synthetic@example.invalid"}
	if err := app.GetDB().Create(email).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.GetDB().Delete(email) })

	templateID := strconv.FormatUint(template.ID, 10)
	emailID := strconv.FormatUint(email.ID, 10)
	emailController := NewEmailController(app)
	templateController := NewEmailTemplateController(app)
	tests := []struct {
		name, path, permission, id string
		run                        func(echo.Context) error
	}{
		{"email list", "/api/email", "find_email", "", emailController.Query},
		{"email count", "/api/email/count", "find_email", "", emailController.Count},
		{"email detail", "/api/email/" + emailID, "find_email", emailID, emailController.FindOne},
		{"template list", "/api/email-template", "find_email-template", "", templateController.Query},
		{"template count", "/api/email-template/count", "find_email-template", "", templateController.Count},
		{"template detail", "/api/email-template/" + templateID, "find_email-template", templateID, templateController.FindOne},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := securityContext(http.MethodGet, tt.path, "")
			ctx.SetParamNames("id")
			ctx.SetParamValues(tt.id)
			if ctx.Can("find_email") || ctx.Can("find_email-template") {
				t.Fatal("test context unexpectedly has a read permission")
			}
			err := tt.run(ctx)
			httpErr, ok := err.(*echo.HTTPError)
			if !ok || httpErr.Code != http.StatusForbidden {
				t.Fatalf("unauthorized read status: got error=%v, want HTTP 403", err)
			}
			body := ctx.Response().Writer.(*httptest.ResponseRecorder).Body
			if body.Len() != 0 || strings.Contains(body.String(), "synthetic-subject") || strings.Contains(body.String(), `"count"`) {
				t.Fatalf("unauthorized read disclosed data: body=%q", body.String())
			}

			authorized := securityContext(http.MethodGet, tt.path, "")
			authorized.IsAuthenticated = true
			authorized.Roles = []string{"administrator"}
			authorized.SetParamNames("id")
			authorized.SetParamValues(tt.id)
			if !authorized.Can(tt.permission) {
				t.Fatalf("administrator test role lacks %s", tt.permission)
			}
			if err := tt.run(authorized); err != nil || authorized.Response().Status != http.StatusOK {
				t.Fatalf("authorized read failed: status=%d error=%v", authorized.Response().Status, err)
			}
			authorizedBody := authorized.Response().Writer.(*httptest.ResponseRecorder).Body
			if strings.Contains(tt.name, "count") {
				var count struct {
					Count int64 `json:"count"`
				}
				if err := json.Unmarshal(authorizedBody.Bytes(), &count); err != nil || count.Count < 1 {
					t.Fatal("authorized count did not include the synthetic record")
				}
			} else if !strings.Contains(authorizedBody.String(), "synthetic-subject") {
				t.Fatal("authorized response did not contain the synthetic record")
			}
		})
	}
}

func TestSecurityReproduction_MissingRecordPanics(t *testing.T) {
	app := bolo.GetApp()
	for _, tt := range []struct {
		name, body string
		run        func(echo.Context) error
	}{
		{"email", `{"email":null}`, NewEmailController(app).Create},
		{"template", `{"email-template":null}`, NewEmailTemplateController(app).Create},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := securityContext(http.MethodPost, "/api/"+tt.name, tt.body)
			ctx.IsAuthenticated = true
			ctx.Roles = []string{"administrator"}
			panicked := false
			func() {
				defer func() { panicked = recover() != nil }()
				_ = tt.run(ctx)
			}()
			if !panicked {
				t.Fatal("missing record did not trigger panic")
			}
		})
	}
}

func TestSecurityReproduction_SensitiveLogFields(t *testing.T) {
	t.Setenv("ENABLE_EMAIL_DELIVERY", "")
	t.Setenv("SMTP_USER", "")
	var output bytes.Buffer
	logger := logrus.StandardLogger()
	previousOutput, previousLevel := logger.Out, logger.GetLevel()
	logger.SetOutput(&output)
	logger.SetLevel(logrus.DebugLevel)
	t.Cleanup(func() { logger.SetOutput(previousOutput); logger.SetLevel(previousLevel) })
	previousStdOutput := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previousStdOutput) })
	message := &Email{To: "synthetic@example.invalid", Subject: "synthetic-subject", Text: "synthetic-text-marker", HTML: "synthetic-html-marker"}
	_ = message.Send()
	_ = message.QueueToSend()
	_ = message.Requeue()
	if !strings.Contains(output.String(), "synthetic-text-marker") || !strings.Contains(output.String(), "synthetic-html-marker") || !strings.Contains(output.String(), "synthetic-subject") {
		t.Fatal("disabled-delivery log did not contain synthetic message contents")
	}
	output.Reset()
	template := &EmailTemplateModel{Type: "security-repro-log", Text: "synthetic-template-marker"}
	if err := bolo.GetApp().GetDB().Create(template).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bolo.GetApp().GetDB().Delete(template) })
	_, err := NewEmailWithTemplate(&EmailOpts{TemplateName: template.Type})
	if err != nil || !strings.Contains(output.String(), "synthetic-template-marker") {
		t.Fatal("template debug log did not contain synthetic template content")
	}
}

func TestSecurityReproduction_UntrustedSMTPAccepted(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:    x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:    x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan bool, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			accepted <- false
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		conn.Write([]byte("220 local ESMTP\r\n"))
		reader := bufio.NewReader(conn)
		if line, err := reader.ReadString('\n'); err != nil || !strings.HasPrefix(line, "EHLO ") {
			accepted <- false
			return
		}
		conn.Write([]byte("250-local\r\n250 STARTTLS\r\n"))
		if line, err := reader.ReadString('\n'); err != nil || line != "STARTTLS\r\n" {
			accepted <- false
			return
		}
		conn.Write([]byte("220 Ready\r\n"))
		server := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{certDER}, PrivateKey: key}}})
		accepted <- server.Handshake() == nil
	}()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	t.Setenv("SMTP_HOST", "127.0.0.1")
	t.Setenv("SMTP_PORT", port)
	t.Setenv("SMTP_USER", "synthetic-user")
	t.Setenv("SMTP_PASSWORD", "synthetic-password")
	t.Setenv("SMTP_FROM", "synthetic@example.invalid")
	t.Setenv("ENABLE_EMAIL_DELIVERY", "true")
	t.Setenv("GO_ENV", "production")
	_ = (&Email{To: "synthetic@example.invalid", Subject: "synthetic-subject", Text: "synthetic-body"}).Send()
	if !<-accepted {
		t.Fatal("SMTP did not complete TLS handshake with untrusted local certificate")
	}
}
