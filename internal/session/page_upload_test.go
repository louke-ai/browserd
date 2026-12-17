package session

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractURLFromResponse(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		dotPath string
		want    string
		wantErr bool
	}{
		{
			name:    "json_explicit_nested_path",
			body:    `{"code":0,"data":{"url":"https://img2024.cnblogs.com/blog/123/a.png"}}`,
			dotPath: "data.url",
			want:    "https://img2024.cnblogs.com/blog/123/a.png",
		},
		{
			name: "json_auto_detect_message_field",
			body: `{"success":true,"message":"https://img2024.cnblogs.com/blog/123/b.png"}`,
			want: "https://img2024.cnblogs.com/blog/123/b.png",
		},
		{
			name: "plain_text_url",
			body: `https://img2024.cnblogs.com/blog/123/c.jpg`,
			want: "https://img2024.cnblogs.com/blog/123/c.jpg",
		},
		{
			name:    "missing_url_fails",
			body:    `{"success":false,"error":"unauthorized"}`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := extractURLFromResponse(tc.body, tc.dotPath)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestShouldSkipSourceAndResolveLocalBytes(t *testing.T) {
	if !shouldSkipSource("https://img2024.cnblogs.com/blog/1/a.png", []string{"cnblogs.com"}) {
		t.Fatalf("expected cnblogs image to be skipped")
	}
	if shouldSkipSource("https://mmbiz.qpic.cn/sz_mmbiz_png/abc", []string{"cnblogs.com"}) {
		t.Fatalf("did not expect external image to be skipped")
	}

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "sample.png")
	if err := os.WriteFile(imgPath, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, 0o644); err != nil {
		t.Fatalf("write sample.png: %v", err)
	}
	data, name, mimeType, err := resolveSourceBytes(context.Background(), "sample.png", dir, "")
	if err != nil {
		t.Fatalf("resolveSourceBytes relative: %v", err)
	}
	if len(data) != 8 || name != "sample.png" || mimeType == "" {
		t.Fatalf("unexpected resolved local image: len=%d name=%q mime=%q", len(data), name, mimeType)
	}
}


func TestRewriteTextFileWithReplacementsPreservesBasename(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "测试文章.md")
	orig := "# 标题\n![a](https://ext.example.com/1.png)\n![b](./local.png)\n"
	if err := os.WriteFile(src, []byte(orig), 0o644); err != nil {
		t.Fatalf("write orig: %v", err)
	}
	outPath, err := rewriteTextFileWithReplacements(src, "", []PageUploadReplacePair{
		{From: "https://ext.example.com/1.png", To: "https://img2024.cnblogs.com/1.png"},
		{From: "./local.png", To: "https://img2024.cnblogs.com/2.png"},
	})
	if err != nil {
		t.Fatalf("rewriteTextFileWithReplacements: %v", err)
	}
	defer os.RemoveAll(filepath.Dir(outPath))
	if filepath.Base(outPath) != "测试文章.md" {
		t.Fatalf("expected preserved basename 测试文章.md, got %q", filepath.Base(outPath))
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read rewritten: %v", err)
	}
	want := "# 标题\n![a](https://img2024.cnblogs.com/1.png)\n![b](https://img2024.cnblogs.com/2.png)\n"
	if string(got) != want {
		t.Fatalf("rewritten mismatch:\ngot:  %q\nwant: %q", string(got), want)
	}
}
