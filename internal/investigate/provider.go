package investigate

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Config struct {
	Provider, Model, InferenceURL, Token string
	NonProduction                        bool
	CA                                   []byte
}
type client struct {
	config   Config
	endpoint string
	http     *http.Client
}

func NewModel(c Config) (Model, error) {
	if strings.TrimSpace(c.Model) == "" {
		return nil, errors.New("set CURATOR_MODEL")
	}
	if !c.NonProduction && c.Provider != "openshift-ai" {
		return nil, errors.New("production requires openshift-ai")
	}
	var endpoint string
	switch c.Provider {
	case "openshift-ai":
		u, err := url.Parse(c.InferenceURL)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
			return nil, errors.New("set CURATOR_INFERENCE_URL to the OpenShift AI HTTPS inference endpoint")
		}
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if !c.NonProduction && !strings.HasSuffix(host, ".svc") && !strings.HasSuffix(host, ".svc.cluster.local") {
			return nil, errors.New("production inference requires an internal service DNS name")
		}
		endpoint = u.JoinPath("chat/completions").String()
	case "openai":
		endpoint = "https://api.openai.com/v1/chat/completions"
	case "anthropic":
		endpoint = "https://api.anthropic.com/v1/messages"
	default:
		return nil, errors.New("unsupported provider")
	}
	if c.Provider != "openshift-ai" && c.Token == "" {
		return nil, errors.New("missing hosted inference token")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if len(c.CA) > 0 {
		pool, err := x509.SystemCertPool()
		if err != nil || !pool.AppendCertsFromPEM(c.CA) {
			return nil, errors.New("invalid inference CA bundle")
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: pool}
	}
	if !c.NonProduction {
		tr.Proxy = nil
	}
	return &client{c, endpoint, &http.Client{Transport: tr, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *client) Assess(ctx context.Context, input Case) (string, error) {
	log := logger(ctx)
	bad := errors.New("inference failed")
	data, err := json.Marshal(input)
	if err != nil || len(data) > 8192 {
		log.Warn("Model input invalid or exceeds 8192 bytes")
		return "", bad
	}
	user := map[string]string{"role": "user", "content": string(data)}
	body := map[string]any{"model": c.config.Model}
	if c.config.Provider == "anthropic" {
		body["system"] = instructions
		body["messages"] = []any{user}
		body["max_tokens"] = 512
		if c.config.Model == "claude-opus-5-6" {
			// Adaptive thinking shares the output budget with the final JSON.
			body["max_tokens"] = 4096
			body["output_config"] = map[string]string{"effort": "low"}
		}
	} else {
		body["messages"] = []any{map[string]string{"role": "system", "content": instructions}, user}
		if c.config.Provider == "openai" {
			body["max_completion_tokens"] = 512
		} else {
			body["max_tokens"] = 512
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", bad
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", bad
	}
	req.Header.Set("Content-Type", "application/json")
	if c.config.Provider == "anthropic" {
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("x-api-key", c.config.Token)
	} else if c.config.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.config.Token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		log.Warn("Model transport failed", "timeout", errors.Is(err, context.DeadlineExceeded), "cancelled", errors.Is(err, context.Canceled))
		return "", bad
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		log.Warn("Model request rejected", "http_status", res.StatusCode)
		return "", bad
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(raw) > 65536 {
		return "", bad
	}
	var response struct {
		Choices []struct {
			Message struct{ Content string }
			Finish  string `json:"finish_reason"`
		}
		Content []struct{ Type, Text string }
		Stop    string `json:"stop_reason"`
		Usage   struct {
			Input      *int `json:"input_tokens"`
			Output     *int `json:"output_tokens"`
			Prompt     *int `json:"prompt_tokens"`
			Completion *int `json:"completion_tokens"`
		}
	}
	if json.Unmarshal(raw, &response) != nil {
		return "", bad
	}
	// Log only known metadata, never provider text, reasoning or error bodies.
	in, out := response.Usage.Input, response.Usage.Output
	stop := response.Stop
	if c.config.Provider != "anthropic" {
		in, out = response.Usage.Prompt, response.Usage.Completion
		if len(response.Choices) == 1 {
			stop = response.Choices[0].Finish
		}
	}
	switch stop {
	case "stop", "end_turn", "max_tokens", "length", "refusal", "content_filter", "tool_use", "tool_calls":
	default:
		stop = "other"
	}
	if in != nil {
		log = log.With("input_tokens", *in)
	}
	if out != nil {
		log = log.With("output_tokens", *out)
	}
	log.Info("Model response received", "http_status", res.StatusCode, "stop", stop)
	if c.config.Provider == "anthropic" {
		if response.Stop != "end_turn" {
			return "", bad
		}
		var answer string
		for _, block := range response.Content {
			switch block.Type {
			case "thinking", "redacted_thinking":
				continue
			case "text":
				if answer != "" || strings.TrimSpace(block.Text) == "" {
					return "", bad
				}
				answer = block.Text
			default:
				return "", bad
			}
		}
		if answer == "" {
			return "", bad
		}
		return answer, nil
	}
	if len(response.Choices) != 1 || response.Choices[0].Finish != "stop" {
		return "", bad
	}
	return response.Choices[0].Message.Content, nil
}
