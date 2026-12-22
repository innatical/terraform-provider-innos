package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	server    string
	token     string
	userAgent string
	http      *http.Client
}

type Problem struct {
	Service string `json:"service"`
	Message string `json:"message"`
}

type APIError struct {
	Status   int
	Code     string
	Detail   string
	Problems []Problem
}

func (e *APIError) Error() string {
	if len(e.Problems) > 0 {
		lines := make([]string, 0, len(e.Problems))
		for _, p := range e.Problems {
			if p.Service != "" {
				lines = append(lines, fmt.Sprintf("%s: %s", p.Service, p.Message))
			} else {
				lines = append(lines, p.Message)
			}
		}
		return "the deploy file has problems:\n" + strings.Join(lines, "\n")
	}
	switch {
	case e.Status == http.StatusUnauthorized:
		return "the cluster didn't accept the token. Make a developer token in Settings and pass it as token or INNOS_TOKEN."
	case e.Detail != "":
		return fmt.Sprintf("%s: %s", e.Code, e.Detail)
	case e.Code != "":
		return fmt.Sprintf("the cluster refused with %d (%s)", e.Status, e.Code)
	default:
		return fmt.Sprintf("the cluster refused with %d", e.Status)
	}
}

func notFound(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound
}

func normalFingerprint(text string) string {
	return strings.ToUpper(strings.NewReplacer(":", "", " ", "").Replace(text))
}

func NewClient(server, token, fingerprint, version string) (*Client, error) {
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	if server == "" {
		return nil, errors.New("set the cluster's address with server or INNOS_SERVER")
	}
	if !strings.Contains(server, "://") {
		server = "https://" + server
	}
	if _, err := url.Parse(server); err != nil {
		return nil, fmt.Errorf("the server address isn't a URL: %w", err)
	}
	if token == "" {
		return nil, errors.New("set a developer token from Settings with token or INNOS_TOKEN")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if fingerprint != "" {
		want := normalFingerprint(fingerprint)
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true,
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) == 0 {
					return errors.New("the server sent no certificate")
				}
				sum := sha256.Sum256(raw[0])
				if fmt.Sprintf("%X", sum[:]) != want {
					return errors.New("the certificate doesn't match the fingerprint")
				}
				return nil
			},
		}
	}
	return &Client{
		server:    server,
		token:     token,
		userAgent: "terraform-provider-innos/" + version,
		http:      &http.Client{Transport: transport, Timeout: 3 * time.Minute},
	}, nil
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.server+path, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("User-Agent", c.userAgent)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %w", c.server, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if err != nil {
		return err
	}
	if response.StatusCode >= 300 {
		var reply struct {
			Error    string    `json:"error"`
			Detail   string    `json:"detail"`
			Problems []Problem `json:"problems"`
		}
		_ = json.Unmarshal(data, &reply)
		return &APIError{
			Status:   response.StatusCode,
			Code:     reply.Error,
			Detail:   reply.Detail,
			Problems: reply.Problems,
		}
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

func escape(segment string) string {
	return url.PathEscape(segment)
}
