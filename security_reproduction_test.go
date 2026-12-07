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
	"encoding/pem"
	"errors"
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
	for _, tt := range tests {
		t.Run("route "+tt.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			app.GetRouter().ServeHTTP(response, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if response.Code != http.StatusForbidden || strings.Contains(response.Body.String(), "synthetic-subject") || strings.Contains(response.Body.String(), `"count"`) {
				t.Fatal("unauthorized GET route did not deny access without disclosing a record or count")
			}
		})
	}
}

func TestSecurityReproduction_MissingRecordPanics(t *testing.T) {
	app := bolo.GetApp()
	missingBodies := []struct{ name, body string }{
		{"null field", `{"%s":null}`},
		{"omitted field", `{}`},
		{"null body", `null`},
	}
	resources := []struct {
		name, key string
		create    func(echo.Context) error
		update    func(echo.Context) error
		newRecord func() interface{}
		find      func(string, interface{}) error
	}{
		{"email", "email", NewEmailController(app).Create, NewEmailController(app).Update,
			func() interface{} { return &EmailModel{Subject: "security-update-email"} },
			func(id string, out interface{}) error { return EmailFindOne(id, out.(*EmailModel)) }},
		{"email-template", "email-template", NewEmailTemplateController(app).Create, NewEmailTemplateController(app).Update,
			func() interface{} { return &EmailTemplateModel{Type: "security-update-template"} },
			func(id string, out interface{}) error { return EmailTemplateFindOne(id, out.(*EmailTemplateModel)) }},
	}
	for _, resource := range resources {
		t.Run(resource.name, func(t *testing.T) {
			for _, missing := range missingBodies {
				t.Run(missing.name, func(t *testing.T) {
					body := strings.ReplaceAll(missing.body, "%s", resource.key)
					ctx := securityContext(http.MethodPost, "/api/"+resource.name, body)
					ctx.IsAuthenticated = true
					ctx.Roles = []string{"administrator"}
					err := resource.create(ctx)
					if httpStatus(err) != http.StatusBadRequest {
						t.Fatalf("create missing record status: got %v, want HTTP 400", err)
					}
				})
			}

			unauthorized := securityContext(http.MethodPost, "/api/"+resource.name, "null")
			if err := resource.create(unauthorized); httpStatus(err) != http.StatusForbidden {
				t.Fatalf("unauthorized create status: got %v, want HTTP 403 before body validation", err)
			}

			validBody := `{"` + resource.key + `":{}}`
			valid := securityContext(http.MethodPost, "/api/"+resource.name, validBody)
			valid.IsAuthenticated = true
			valid.Roles = []string{"administrator"}
			if err := resource.create(valid); err != nil || valid.Response().Status != http.StatusCreated {
				t.Fatalf("valid create status: got %d, error=%v; want HTTP 201", valid.Response().Status, err)
			}
			var id uint64
			switch record := valid.Response().Writer.(*httptest.ResponseRecorder).Body; resource.name {
			case "email":
				var response EmailFindOneJSONResponse
				if err := json.Unmarshal(record.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				id = response.Record.ID
			case "email-template":
				var response EmailTemplateFindOneJSONResponse
				if err := json.Unmarshal(record.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				id = response.Record.ID
			}
			if id == 0 {
				t.Fatal("valid create response did not contain a persisted ID")
			}
			persisted := resource.newRecord()
			if err := resource.find(strconv.FormatUint(id, 10), persisted); err != nil {
				t.Fatalf("created record was not persisted: %v", err)
			}
			t.Cleanup(func() {
				if resource.name == "email" {
					app.GetDB().Unscoped().Delete(&EmailModel{}, id)
				} else {
					app.GetDB().Unscoped().Delete(&EmailTemplateModel{}, id)
				}
			})

			// Update binds into an already populated record; a null body is not the Create panic.
			for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodPut} {
				t.Run("update "+method+" null body", func(t *testing.T) {
					ctx := securityContext(method, "/api/"+resource.name+"/"+strconv.FormatUint(id, 10), "null")
					ctx.IsAuthenticated = true
					ctx.Roles = []string{"administrator"}
					ctx.SetParamNames("id")
					ctx.SetParamValues(strconv.FormatUint(id, 10))
					if err := resource.update(ctx); err != nil || ctx.Response().Status != http.StatusOK {
						t.Fatalf("update null body: status=%d error=%v; want HTTP 200", ctx.Response().Status, err)
					}
					persisted := resource.newRecord()
					if err := resource.find(strconv.FormatUint(id, 10), persisted); err != nil {
						t.Fatal(err)
					}
					if resource.name == "email" && persisted.(*EmailModel).ID != id || resource.name == "email-template" && persisted.(*EmailTemplateModel).ID != id {
						t.Fatal("update with null body did not preserve the existing record")
					}
				})
			}
		})
	}

	// Exercise the plugin's actual POST routes; the local router context has no ACL role.
	for _, path := range []string{"/api/email", "/api/email-template"} {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("null"))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		app.GetRouter().ServeHTTP(recorder, req)
		if recorder.Code != http.StatusForbidden {
			t.Errorf("local route %s returned %d, want HTTP 403 before body validation", path, recorder.Code)
		}
	}
}

func httpStatus(err error) int {
	if httpErr, ok := err.(*echo.HTTPError); ok {
		return httpErr.Code
	}
	return 0
}

func TestSecurityReproduction_SensitiveLogFields(t *testing.T) {
	var output bytes.Buffer
	logger := logrus.StandardLogger()
	previousOutput, previousLevel := logger.Out, logger.GetLevel()
	logger.SetOutput(&output)
	logger.SetLevel(logrus.DebugLevel)
	t.Cleanup(func() { logger.SetOutput(previousOutput); logger.SetLevel(previousLevel) })
	previousStdOutput := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previousStdOutput) })
	markers := []string{"synthetic-recipient-marker", "synthetic-subject-marker", "synthetic-text-marker", "synthetic-html-marker", "synthetic-template-type-marker", "synthetic-template-content-marker"}
	message := &Email{To: "synthetic-recipient-marker@example.invalid", Subject: "synthetic-subject-marker", Text: "synthetic-text-marker", HTML: "synthetic-html-marker"}
	assertSafeLogs := func(events ...string) {
		t.Helper()
		captured := output.String()
		for _, marker := range markers {
			if strings.Contains(captured, marker) {
				t.Fatalf("captured logs contain a synthetic sensitive marker (%d bytes)", len(captured))
			}
		}
		for _, event := range events {
			if !strings.Contains(captured, event) {
				t.Fatalf("captured logs are missing operational event %q", event)
			}
		}
		output.Reset()
	}

	t.Setenv("ENABLE_EMAIL_DELIVERY", "true")
	t.Setenv("SMTP_USER", "")
	t.Setenv("SMTP_PASSWORD", "")
	t.Setenv("SMTP_FROM", "")
	t.Setenv("SMTP_HOST", "")
	if err := message.Send(); err != nil {
		t.Fatal("send with missing configuration returned an error")
	}
	assertSafeLogs("Email.Send Email delivery configuration not found")

	t.Setenv("ENABLE_EMAIL_DELIVERY", "")
	t.Setenv("SMTP_USER", "synthetic-user")
	t.Setenv("SMTP_PASSWORD", "synthetic-password")
	t.Setenv("SMTP_FROM", "synthetic@example.invalid")
	t.Setenv("SMTP_HOST", "localhost")
	t.Setenv("SMTP_PORT", "587")
	if err := message.Send(); err != nil {
		t.Fatal("disabled send returned an error")
	}
	if err := message.QueueToSend(); err != nil {
		t.Fatal("disabled queue returned an error")
	}
	for message.DeliveryAttempts < 3 {
		if err := message.Requeue(); err != nil {
			t.Fatal("disabled requeue returned an error")
		}
	}
	assertSafeLogs("Email.Send Email delivery disabled", "QueueToSend: Skipping email delivery", "requeuing email", "max requeue limit")

	t.Setenv("ENABLE_EMAIL_DELIVERY", "true")
	listener, serverDone := startSecuritySMTPServer(t, true, "localhost")
	defer listener.Close()
	configureSecuritySMTP(t, listener, "development")
	t.Setenv("SMTP_HOST", "localhost")
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(serverDone.certPEM) {
		t.Fatal("could not trust synthetic SMTP test certificate")
	}
	previousTLSConfig := smtpTLSConfig
	smtpTLSConfig = func(host string) *tls.Config { return &tls.Config{ServerName: host, RootCAs: roots} }
	t.Cleanup(func() { smtpTLSConfig = previousTLSConfig })
	if err := message.QueueToSend(); err != nil {
		t.Fatalf("enabled queue fallback send failed (%T)", err)
	}
	if !<-serverDone.done {
		t.Fatal("enabled queue fallback did not deliver to local SMTP server")
	}
	assertSafeLogs("QueueToSend: Will send email")

	closedListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal("could not allocate local SMTP failure port")
	}
	_, failurePort, err := net.SplitHostPort(closedListener.Addr().String())
	if err != nil {
		t.Fatal("could not read local SMTP failure port")
	}
	if err := closedListener.Close(); err != nil {
		t.Fatal("could not close local SMTP failure port")
	}
	t.Setenv("SMTP_PORT", failurePort)
	if err := message.Send(); err == nil {
		t.Fatal("SMTP send failure was not returned to caller")
	}
	assertSafeLogs("Email.Send Error on send email")

	template := &EmailTemplateModel{Type: "synthetic-template-type-marker", Subject: "synthetic-subject-marker", Text: "synthetic-template-content-marker", Html: "synthetic-html-marker"}
	if err := bolo.GetApp().GetDB().Create(template).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bolo.GetApp().GetDB().Delete(template) })
	_, err = NewEmailWithTemplate(&EmailOpts{TemplateName: template.Type})
	if err != nil {
		t.Fatal("template render failed")
	}
	assertSafeLogs("NewEmailWithTemplate template found")
}

func TestSecurityReproduction_UntrustedSMTPAccepted(t *testing.T) {
	for _, env := range []string{"production", "development"} {
		t.Run(env, func(t *testing.T) {
			listener, serverDone := startSecuritySMTPServer(t, false, "localhost")
			defer listener.Close()
			configureSecuritySMTP(t, listener, env)
			t.Setenv("SMTP_HOST", "localhost")
			err := (&Email{To: "synthetic@example.invalid", Subject: "synthetic-subject", Text: "synthetic-body"}).Send()
			var unknownAuthority x509.UnknownAuthorityError
			if !errors.As(err, &unknownAuthority) {
				t.Fatal("send was not rejected because of an untrusted SMTP certificate")
			}
			if <-serverDone.done {
				t.Fatal("SMTP server completed TLS handshake with an untrusted certificate")
			}
		})
	}
}

func TestSecurityTrustedSMTP(t *testing.T) {
	listener, serverDone := startSecuritySMTPServer(t, true, "localhost")
	defer listener.Close()
	configureSecuritySMTP(t, listener, "development")
	t.Setenv("SMTP_HOST", "localhost")
	// Trust only the synthetic local test certificate for this test process.
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(serverDone.certPEM) {
		t.Fatal("could not trust synthetic SMTP test certificate")
	}
	previousTLSConfig := smtpTLSConfig
	smtpTLSConfig = func(host string) *tls.Config { return &tls.Config{ServerName: host, RootCAs: roots} }
	t.Cleanup(func() { smtpTLSConfig = previousTLSConfig })
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SMTP_PORT", port)
	if err := (&Email{To: "synthetic@example.invalid", Subject: "synthetic-subject", Text: "synthetic-body"}).Send(); err != nil {
		t.Fatalf("send failed with trusted matching SMTP certificate: %v", err)
	}
	if !<-serverDone.done {
		t.Fatal("SMTP server did not complete trusted TLS handshake and receive the message")
	}
}

func TestSecurityTrustedSMTPRejectsHostnameMismatch(t *testing.T) {
	listener, serverDone := startSecuritySMTPServer(t, false, "different.invalid")
	defer listener.Close()
	configureSecuritySMTP(t, listener, "production")
	t.Setenv("SMTP_HOST", "localhost")
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(serverDone.certPEM) {
		t.Fatal("could not trust synthetic SMTP test certificate")
	}
	previousTLSConfig := smtpTLSConfig
	smtpTLSConfig = func(host string) *tls.Config { return &tls.Config{ServerName: host, RootCAs: roots} }
	t.Cleanup(func() { smtpTLSConfig = previousTLSConfig })
	err := (&Email{To: "synthetic@example.invalid", Subject: "synthetic-subject", Text: "synthetic-body"}).Send()
	var hostnameError x509.HostnameError
	if !errors.As(err, &hostnameError) {
		t.Fatal("send was not rejected because of a wrong SMTP hostname")
	}
	if <-serverDone.done {
		t.Fatal("SMTP server completed TLS handshake with a hostname mismatch")
	}
}

type securitySMTPResult struct {
	done    chan bool
	certPEM []byte
}

func startSecuritySMTPServer(t *testing.T, trusted bool, certificateHost string) (net.Listener, *securitySMTPResult) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{certificateHost}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, certTemplate, certTemplate, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	result := &securitySMTPResult{done: make(chan bool, 1), certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			result.done <- false
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		conn.Write([]byte("220 local ESMTP\r\n"))
		reader := bufio.NewReader(conn)
		if line, err := reader.ReadString('\n'); err != nil || !strings.HasPrefix(line, "EHLO ") {
			result.done <- false
			return
		}
		conn.Write([]byte("250-local\r\n250 STARTTLS\r\n"))
		if line, err := reader.ReadString('\n'); err != nil || line != "STARTTLS\r\n" {
			result.done <- false
			return
		}
		conn.Write([]byte("220 Ready\r\n"))
		server := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{certDER}, PrivateKey: key}}})
		if err := server.Handshake(); err != nil {
			result.done <- false
			return
		}
		if !trusted {
			result.done <- true
			return
		}
		serverConn := bufio.NewReader(server)
		if !smtpCommand(serverConn, server, "EHLO", "250-local\r\n250 AUTH PLAIN\r\n") || !smtpCommand(serverConn, server, "AUTH PLAIN", "235 authenticated\r\n") || !smtpCommand(serverConn, server, "MAIL FROM:", "250 sender\r\n") || !smtpCommand(serverConn, server, "RCPT TO:", "250 recipient\r\n") || !smtpCommand(serverConn, server, "DATA", "354 continue\r\n") {
			result.done <- false
			return
		}
		for {
			line, err := serverConn.ReadString('\n')
			if err != nil {
				result.done <- false
				return
			}
			if line == ".\r\n" {
				break
			}
		}
		_, _ = server.Write([]byte("250 queued\r\n"))
		result.done <- true
	}()
	return listener, result
}

func smtpCommand(reader *bufio.Reader, conn net.Conn, prefix, response string) bool {
	line, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, prefix) {
		return false
	}
	_, err = conn.Write([]byte(response))
	return err == nil
}

func configureSecuritySMTP(t *testing.T, listener net.Listener, env string) {
	t.Helper()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SMTP_HOST", "127.0.0.1")
	t.Setenv("SMTP_PORT", port)
	t.Setenv("SMTP_USER", "synthetic-user")
	t.Setenv("SMTP_PASSWORD", "synthetic-password")
	t.Setenv("SMTP_FROM", "synthetic@example.invalid")
	t.Setenv("ENABLE_EMAIL_DELIVERY", "true")
	t.Setenv("GO_ENV", env)
}
