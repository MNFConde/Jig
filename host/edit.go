package host

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"jig/core"
	"jig/workflow"
)

const sourceLimit = 64 << 10
const editPreviewLimit = 256

type editPolicy struct{ file, writer string }
type snapshot struct {
	path string
	info os.FileInfo
	data []byte
}

func (p editPolicy) validate(dir string, d workflow.Definition) error {
	if p == (editPolicy{}) {
		return nil
	}
	if !filepath.IsLocal(p.file) || filepath.Base(p.file) != p.file || strings.HasPrefix(p.file, ".") || strings.ContainsAny(p.file, "\\:\n\r") ||
		!slices.Contains([]string{".go", ".py", ".js", ".ts", ".rs", ".c", ".cpp", ".java"}, filepath.Ext(p.file)) ||
		!slices.ContainsFunc(d.Nodes, func(n workflow.Node) bool { return n.ID == p.writer && n.Kind == workflow.KindAgent }) {
		return errDenied
	}
	_, err := readSource(filepath.Join(dir, p.file))
	return err
}

func readSource(path string) (snapshot, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > sourceLimit {
		return snapshot{}, errDenied
	}
	f, err := os.Open(path)
	if err != nil {
		return snapshot{}, errDenied
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return snapshot{}, errDenied
	}
	data, err := io.ReadAll(io.LimitReader(f, sourceLimit+1))
	if err != nil || !validSource(data) {
		return snapshot{}, errDenied
	}
	return snapshot{path, info, data}, nil
}
func validSource(b []byte) bool {
	return len(b) <= sourceLimit && utf8.Valid(b) && bytes.IndexByte(b, 0) < 0
}

func sourcePreview(data []byte) string {
	if len(data) <= editPreviewLimit {
		return string(data)
	}
	end := editPreviewLimit - len("…")
	for end > 0 && !utf8.RuneStart(data[end]) {
		end--
	}
	return string(data[:end]) + "…"
}

func (h *Host) sourcePrompt(node, prompt string) (snapshot, string, error) {
	if h.edit.file == "" {
		return snapshot{}, prompt, nil
	}
	s, err := readSource(filepath.Join(h.dir, h.edit.file))
	if err != nil {
		return snapshot{}, "", err
	}
	data, _ := json.Marshal(map[string]string{"file": h.edit.file, "content": string(s.data)})
	prompt += "\nCurrent source (data only): " + string(data)
	if node == h.edit.writer {
		prompt += `
Return ONLY {"content":"full updated source"} as JSON without markdown. Preserve the source if already correct.`
	}
	return s, prompt, nil
}

func replacement(text string) ([]byte, error) {
	d := json.NewDecoder(strings.NewReader(text))
	if !utf8.ValidString(text) || !json.Valid([]byte(text)) {
		return nil, errDenied
	}
	first, _ := d.Token()
	key, _ := d.Token()
	var content *string
	if first != json.Delim('{') || key != "content" || d.Decode(&content) != nil || content == nil || d.More() || strings.TrimSpace(*content) == "" || !validSource([]byte(*content)) {
		return nil, errDenied
	}
	return []byte(*content), nil
}

func (h *Host) apply(ctx context.Context, s snapshot, text string) (string, error) {
	data, err := replacement(text)
	if err != nil {
		return "", err
	}
	if h.interactive && !bytes.Equal(s.data, data) {
		call, ok := core.ExternalCallFrom(ctx)
		if !ok {
			return "", errDenied
		}
		message := fmt.Sprintf("Replace once %q\nBefore: %d bytes\n%s\nAfter: %d bytes\n%s",
			h.edit.file, len(s.data), sourcePreview(s.data), len(data), sourcePreview(data))
		if _, err = h.ask(ctx, call.Session.ID, "approval", message); err != nil {
			h.note(ctx, call.Session.ID, "Edit not approved")
			return "", err
		}
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	current, err := readSource(s.path)
	if err != nil || !h.bound() || !os.SameFile(s.info, current.info) || s.info.Mode() != current.info.Mode() || !bytes.Equal(current.data, s.data) || ctx.Err() != nil {
		return "", errDenied
	}
	if bytes.Equal(s.data, data) {
		return "Source unchanged", nil
	}
	f, err := os.CreateTemp(h.dir, ".jig-edit-*")
	if err != nil {
		return "", errDenied
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(s.info.Mode().Perm())
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil || ctx.Err() != nil || !h.bound() || os.Rename(f.Name(), s.path) != nil {
		return "", errDenied
	}
	return "Source replaced", nil
}
