package session

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxPageUploadFileBytes = 20 * 1024 * 1024 // 20 MB per asset

var urlExtractRe = regexp.MustCompile(`https?://[^\s"'<>\\]+`)

// PageUploadFetchRequest configures a domain-agnostic batch multipart upload executed inside
// the active browser page context (carrying live session cookies via fetch credentials:'include').
type PageUploadFetchRequest struct {
	Sources          []string          `json:"sources"`
	BaseDir          string            `json:"base_dir,omitempty"`
	Endpoint         string            `json:"endpoint"`
	FieldName        string            `json:"field_name,omitempty"`
	ExtraFields      map[string]string `json:"extra_fields,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	ResponseURLPath  string            `json:"response_url_path,omitempty"`
	SkipHostContains []string          `json:"skip_host_contains,omitempty"`
	DownloadReferer  string            `json:"download_referer,omitempty"`
	RewriteFilePath  string            `json:"rewrite_file_path,omitempty"`
	OutputPath       string            `json:"output_path,omitempty"`
	ContextURL       string            `json:"context_url,omitempty"`
}

// PageUploadItemResult describes the outcome for one source image/file.
type PageUploadItemResult struct {
	Source      string `json:"source"`
	UploadedURL string `json:"uploaded_url,omitempty"`
	Skipped     bool   `json:"skipped,omitempty"`
	OK          bool   `json:"ok"`
	Status      int    `json:"http_status,omitempty"`
	Error       string `json:"error,omitempty"`
}

// PageUploadReplacePair matches lok-text-processor.patch replace_strings schema directly.
type PageUploadReplacePair struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// PageUploadFetchResult aggregates batch upload outcomes and ready-to-use patch replacement rules.
type PageUploadFetchResult struct {
	Results           []PageUploadItemResult  `json:"results"`
	ReplaceStrings    []PageUploadReplacePair `json:"replace_strings"`
	UploadedCount     int                     `json:"uploaded_count"`
	SkippedCount      int                     `json:"skipped_count"`
	FailedCount       int                     `json:"failed_count"`
	RewrittenFilePath string                  `json:"rewritten_file_path,omitempty"`
}

// PageUploadFetch downloads/reads each source asset in Go and uploads it via in-page fetch()
// with credentials:'include' so the active browser session's cookies and origin are preserved.
func (s *Session) PageUploadFetch(ctx context.Context, req PageUploadFetchRequest) (*PageUploadFetchResult, error) {
	endpoint := strings.TrimSpace(req.Endpoint)
	if endpoint == "" {
		return nil, fmt.Errorf("page_upload_fetch requires non-empty endpoint")
	}
	parsedEP, err := url.Parse(endpoint)
	if err != nil || (parsedEP.Scheme != "http" && parsedEP.Scheme != "https") || parsedEP.Host == "" {
		return nil, fmt.Errorf("page_upload_fetch requires valid http/https endpoint, got %q", endpoint)
	}
	if len(req.Sources) == 0 {
		return nil, fmt.Errorf("page_upload_fetch requires at least one item in sources")
	}

	fieldName := strings.TrimSpace(req.FieldName)
	if fieldName == "" {
		fieldName = "file"
	}
	if strings.TrimSpace(req.BaseDir) == "" && strings.TrimSpace(req.RewriteFilePath) != "" {
		req.BaseDir = filepath.Dir(strings.TrimSpace(req.RewriteFilePath))
	}

	if ctxURL := strings.TrimSpace(req.ContextURL); ctxURL != "" {
		parsedCtx, pErr := url.Parse(ctxURL)
		if pErr != nil || (parsedCtx.Scheme != "http" && parsedCtx.Scheme != "https") || parsedCtx.Host == "" {
			return nil, fmt.Errorf("page_upload_fetch requires valid http/https context_url, got %q", ctxURL)
		}
		needNav := true
		if curURL, uErr := s.CurrentURL(ctx); uErr == nil {
			if parsedCur, cErr := url.Parse(strings.TrimSpace(curURL)); cErr == nil &&
				strings.EqualFold(parsedCur.Scheme, parsedCtx.Scheme) &&
				strings.EqualFold(parsedCur.Host, parsedCtx.Host) {
				needNav = false
			}
		}
		if needNav {
			if navErr := s.Navigate(ctx, ctxURL, "settle", 1500); navErr != nil {
				return nil, fmt.Errorf("page_upload_fetch navigate context_url %q: %w", ctxURL, navErr)
			}
		}
	}

	client := s.ActiveClient()
	if client == nil {
		return nil, fmt.Errorf("session has no active CDP client")
	}

	res := &PageUploadFetchResult{
		Results:        make([]PageUploadItemResult, 0, len(req.Sources)),
		ReplaceStrings: make([]PageUploadReplacePair, 0, len(req.Sources)),
	}

	seen := make(map[string]bool, len(req.Sources))
	for _, rawSrc := range req.Sources {
		src := strings.TrimSpace(rawSrc)
		if src == "" || seen[src] {
			continue
		}
		seen[src] = true

		if shouldSkipSource(src, req.SkipHostContains) {
			res.Results = append(res.Results, PageUploadItemResult{
				Source:  src,
				Skipped: true,
				OK:      true,
			})
			res.SkippedCount++
			continue
		}

		data, filename, mimeType, rErr := resolveSourceBytes(ctx, src, req.BaseDir, req.DownloadReferer)
		if rErr != nil {
			res.Results = append(res.Results, PageUploadItemResult{
				Source: src,
				OK:     false,
				Error:  rErr.Error(),
			})
			res.FailedCount++
			continue
		}

		b64 := base64.StdEncoding.EncodeToString(data)
		epJSON, _ := json.Marshal(endpoint)
		fieldJSON, _ := json.Marshal(fieldName)
		fileJSON, _ := json.Marshal(filename)
		mimeJSON, _ := json.Marshal(mimeType)
		b64JSON, _ := json.Marshal(b64)
		extraJSON, _ := json.Marshal(req.ExtraFields)
		if req.ExtraFields == nil {
			extraJSON = []byte(`{}`)
		}
		headersJSON, _ := json.Marshal(req.Headers)
		if req.Headers == nil {
			headersJSON = []byte(`{}`)
		}

		js := fmt.Sprintf(`(async () => {
			const endpoint = %s;
			const fieldName = %s;
			const filename = %s;
			const mimeType = %s;
			const b64 = %s;
			const extraFields = %s;
			const customHeaders = %s;

			const bin = atob(b64);
			const bytes = new Uint8Array(bin.length);
			for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
			const blob = new Blob([bytes], { type: mimeType || 'application/octet-stream' });
			const fd = new FormData();
			fd.append(fieldName, blob, filename);
			for (const [k, v] of Object.entries(extraFields || {})) {
				fd.append(k, String(v));
			}
			const resp = await fetch(endpoint, {
				method: 'POST',
				credentials: 'include',
				headers: customHeaders || {},
				body: fd
			});
			const body = await resp.text();
			return { status: resp.status, ok: resp.ok, body };
		})()`, string(epJSON), string(fieldJSON), string(fileJSON), string(mimeJSON), string(b64JSON), string(extraJSON), string(headersJSON))

		rawResp, evalErr := client.EvalAsyncInContext(ctx, 0, js)
		if evalErr != nil {
			res.Results = append(res.Results, PageUploadItemResult{
				Source: src,
				OK:     false,
				Error:  fmt.Sprintf("in-page fetch failed: %v", evalErr),
			})
			res.FailedCount++
			continue
		}

		var fetchOut struct {
			Status int    `json:"status"`
			OK     bool   `json:"ok"`
			Body   string `json:"body"`
		}
		if err := json.Unmarshal(rawResp, &fetchOut); err != nil {
			res.Results = append(res.Results, PageUploadItemResult{
				Source: src,
				OK:     false,
				Error:  fmt.Sprintf("parse fetch output: %v", err),
			})
			res.FailedCount++
			continue
		}
		if !fetchOut.OK {
			snippet := strings.TrimSpace(fetchOut.Body)
			if len(snippet) > 240 {
				snippet = snippet[:240] + "..."
			}
			res.Results = append(res.Results, PageUploadItemResult{
				Source: src,
				OK:     false,
				Status: fetchOut.Status,
				Error:  fmt.Sprintf("upload HTTP %d: %s", fetchOut.Status, snippet),
			})
			res.FailedCount++
			continue
		}

		uploadedURL, uErr := extractURLFromResponse(fetchOut.Body, req.ResponseURLPath)
		if uErr != nil {
			res.Results = append(res.Results, PageUploadItemResult{
				Source: src,
				OK:     false,
				Status: fetchOut.Status,
				Error:  uErr.Error(),
			})
			res.FailedCount++
			continue
		}

		res.Results = append(res.Results, PageUploadItemResult{
			Source:      src,
			UploadedURL: uploadedURL,
			OK:          true,
			Status:      fetchOut.Status,
		})
		res.ReplaceStrings = append(res.ReplaceStrings, PageUploadReplacePair{
			From: src,
			To:   uploadedURL,
		})
		res.UploadedCount++
	}

	// Optional: write a rewritten copy of rewrite_file_path with all uploaded URLs replaced (original file untouched).
	if rwSrc := strings.TrimSpace(req.RewriteFilePath); rwSrc != "" && len(res.ReplaceStrings) > 0 {
		outPath, rwErr := rewriteTextFileWithReplacements(rwSrc, strings.TrimSpace(req.OutputPath), res.ReplaceStrings)
		if rwErr != nil {
			return res, fmt.Errorf("rewrite file after upload: %w", rwErr)
		}
		res.RewrittenFilePath = outPath
	}

	return res, nil
}

func rewriteTextFileWithReplacements(srcPath, outPath string, pairs []PageUploadReplacePair) (string, error) {
	cleanSrc := filepath.Clean(srcPath)
	raw, err := os.ReadFile(cleanSrc)
	if err != nil {
		return "", fmt.Errorf("read rewrite_file_path %q: %w", cleanSrc, err)
	}
	content := string(raw)
	for _, p := range pairs {
		if p.From != "" && p.To != "" {
			content = strings.ReplaceAll(content, p.From, p.To)
		}
	}
	target := outPath
	if target == "" {
		// Write to a sibling temp directory with the exact same basename so platforms that
		// derive the default title from the uploaded filename preserve the exact original title!
		tmpDir, mkErr := os.MkdirTemp("", "lok-browser-rehost-*")
		if mkErr != nil {
			return "", fmt.Errorf("create temp dir for rewritten file: %w", mkErr)
		}
		target = filepath.Join(tmpDir, filepath.Base(cleanSrc))
	} else {
		if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr != nil {
			return "", fmt.Errorf("create output_path dir: %w", mkErr)
		}
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("write rewritten file %q: %w", target, err)
	}
	return target, nil
}

func shouldSkipSource(src string, skipHosts []string) bool {
	if len(skipHosts) == 0 {
		return false
	}
	u, err := url.Parse(src)
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Host)
	for _, needle := range skipHosts {
		n := strings.ToLower(strings.TrimSpace(needle))
		if n != "" && strings.Contains(host, n) {
			return true
		}
	}
	return false
}

func resolveSourceBytes(ctx context.Context, src, baseDir, referer string) ([]byte, string, string, error) {
	lower := strings.ToLower(src)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		dlCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(dlCtx, http.MethodGet, src, nil)
		if err != nil {
			return nil, "", "", fmt.Errorf("build download request: %w", err)
		}
		httpReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		if strings.TrimSpace(referer) != "" {
			httpReq.Header.Set("Referer", strings.TrimSpace(referer))
		}
		resp, err := http.DefaultClient.Do(httpReq)
		if err != nil {
			return nil, "", "", fmt.Errorf("download source image: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, "", "", fmt.Errorf("download source image HTTP %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxPageUploadFileBytes+1))
		if err != nil {
			return nil, "", "", fmt.Errorf("read source image: %w", err)
		}
		if len(data) == 0 {
			return nil, "", "", fmt.Errorf("downloaded image is empty")
		}
		if len(data) > maxPageUploadFileBytes {
			return nil, "", "", fmt.Errorf("downloaded image exceeds %d byte limit", maxPageUploadFileBytes)
		}
		mimeType := strings.TrimSpace(resp.Header.Get("Content-Type"))
		if idx := strings.IndexByte(mimeType, ';'); idx > 0 {
			mimeType = strings.TrimSpace(mimeType[:idx])
		}
		if mimeType == "" || mimeType == "application/octet-stream" {
			mimeType = http.DetectContentType(data)
		}
		filename := "image"
		if u, err := url.Parse(src); err == nil {
			base := path.Base(u.Path)
			if base != "" && base != "/" && base != "." {
				filename = base
			}
		}
		if !strings.Contains(filename, ".") {
			if exts, _ := mime.ExtensionsByType(mimeType); len(exts) > 0 {
				filename += exts[0]
			} else {
				filename += ".png"
			}
		}
		return data, filename, mimeType, nil
	}

	// Local file path (absolute or relative to baseDir)
	localPath := src
	if !filepath.IsAbs(localPath) {
		if strings.TrimSpace(baseDir) == "" {
			return nil, "", "", fmt.Errorf("relative source path %q requires base_dir", src)
		}
		localPath = filepath.Join(strings.TrimSpace(baseDir), localPath)
	}
	localPath = filepath.Clean(localPath)
	info, err := os.Stat(localPath)
	if err != nil {
		return nil, "", "", fmt.Errorf("inspect local file %q: %w", localPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, "", "", fmt.Errorf("source path %q is not a regular file", localPath)
	}
	if info.Size() > maxPageUploadFileBytes {
		return nil, "", "", fmt.Errorf("local file %q exceeds %d byte limit", localPath, maxPageUploadFileBytes)
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return nil, "", "", fmt.Errorf("read local file %q: %w", localPath, err)
	}
	mimeType := mime.TypeByExtension(filepath.Ext(localPath))
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	return data, filepath.Base(localPath), mimeType, nil
}

func extractURLFromResponse(body, dotPath string) (string, error) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return "", fmt.Errorf("upload response body is empty")
	}

	var parsed any
	if json.Unmarshal([]byte(trimmed), &parsed) == nil && parsed != nil {
		// 1. Explicit dot-path (e.g. "url", "data.url", "data.0.url")
		if p := strings.TrimSpace(dotPath); p != "" {
			if val, ok := lookupDotPath(parsed, p); ok {
				if s, ok := val.(string); ok && isHTTPURL(s) {
					return strings.TrimSpace(s), nil
				}
			}
			return "", fmt.Errorf("response_url_path %q did not resolve to an http(s) URL", p)
		}
		// 2. Auto-detect common JSON URL fields
		for _, candidate := range []string{"url", "message", "data.url", "data.imageUrl", "data.src", "imageUrl", "src", "link", "location"} {
			if val, ok := lookupDotPath(parsed, candidate); ok {
				if s, ok := val.(string); ok && isHTTPURL(s) {
					return strings.TrimSpace(s), nil
				}
			}
		}
		if s, ok := parsed.(string); ok && isHTTPURL(s) {
			return strings.TrimSpace(s), nil
		}
	}

	// 3. Fallback: plain-text URL or embedded URL in response body
	if m := urlExtractRe.FindString(trimmed); m != "" {
		return strings.TrimRight(m, `",;)}]'`), nil
	}
	snippet := trimmed
	if len(snippet) > 200 {
		snippet = snippet[:200] + "..."
	}
	return "", fmt.Errorf("could not extract uploaded URL from response: %s", snippet)
}

func lookupDotPath(root any, dotPath string) (any, bool) {
	cur := root
	for _, seg := range strings.Split(dotPath, ".") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		switch node := cur.(type) {
		case map[string]any:
			v, ok := node[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func isHTTPURL(s string) bool {
	t := strings.TrimSpace(strings.ToLower(s))
	return strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://")
}
