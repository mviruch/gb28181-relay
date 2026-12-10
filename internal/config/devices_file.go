package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// devicesFile edits only one top-level list block (devices[] or platforms[])
// of a YAML config as text, so comments, blank lines and formatting elsewhere
// in the file are untouched.
type devicesFile struct {
	section string // top-level key of the list block, e.g. "devices"

	lines    []string // without line endings
	trailing bool     // file ended with a newline
	nl       string

	keyIdx    int // index of the top-level "devices:" line, -1 if absent
	seq       *yaml.Node
	itemSpans []span // one per sequence item
}

type span struct{ start, end int } // [start, end) line indexes

func splitLines(raw []byte) (lines []string, trailing bool, nl string) {
	nl = "\n"
	s := string(raw)
	if strings.Contains(s, "\r\n") {
		nl = "\r\n"
		s = strings.ReplaceAll(s, "\r\n", "\n")
	}
	trailing = strings.HasSuffix(s, "\n")
	if trailing {
		s = s[:len(s)-1]
	}
	if s == "" {
		return nil, trailing, nl
	}
	return strings.Split(s, "\n"), trailing, nl
}

func (f *devicesFile) bytes() []byte {
	s := strings.Join(f.lines, f.nl)
	if f.trailing || len(f.lines) > 0 {
		s += f.nl
	}
	return []byte(s)
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

func isBlank(line string) bool { return strings.TrimSpace(line) == "" }

func isComment(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "#") }

// isTopLevelKey reports a mapping key at column 0.
func isTopLevelKey(line string) bool {
	if line == "" || line[0] == ' ' || line[0] == '#' || line[0] == '\t' {
		return false
	}
	return true
}

func loadDevicesFile(path string) (*devicesFile, error) {
	return loadListFile(path, "devices")
}

func loadListFile(path, section string) (*devicesFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines, trailing, nl := splitLines(raw)
	f := &devicesFile{section: section, lines: lines, trailing: trailing, nl: nl}
	if err := f.reparse(); err != nil {
		return nil, err
	}
	return f, nil
}

// reparse rebuilds the devices[] node and item spans from the current lines.
func (f *devicesFile) reparse() error {
	f.keyIdx = -1
	f.seq = nil
	f.itemSpans = nil
	var doc yaml.Node
	if err := yaml.Unmarshal(f.bytes(), &doc); err != nil {
		return fmt.Errorf("parse yaml: %w", err)
	}
	if len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("config root is not a mapping")
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != f.section {
			continue
		}
		f.keyIdx = root.Content[i].Line - 1
		val := root.Content[i+1]
		switch {
		case val.Kind == yaml.SequenceNode && val.Style&yaml.FlowStyle == 0:
			f.seq = val
		case val.Kind == yaml.SequenceNode: // devices: []
			f.seq = &yaml.Node{Kind: yaml.SequenceNode}
		case val.Kind == yaml.ScalarNode && val.Tag == "!!null":
			f.seq = &yaml.Node{Kind: yaml.SequenceNode}
		default:
			return fmt.Errorf("%s must be a block list", f.section)
		}
	}
	if f.seq != nil {
		f.computeSpans()
	}
	return nil
}

// blockEnd returns the index one past the last line that belongs to the
// devices block: the next top-level key, minus blank/comment lines right
// above it (those are head comments of the next section).
func (f *devicesFile) blockEnd() int {
	end := len(f.lines)
	for i := f.keyIdx + 1; i < len(f.lines); i++ {
		if isTopLevelKey(f.lines[i]) {
			end = i
			break
		}
	}
	for end > f.keyIdx+1 {
		l := f.lines[end-1]
		if isBlank(l) || (isComment(l) && indentOf(l) == 0) {
			end--
			continue
		}
		break
	}
	return end
}

// computeSpans delimits each devices[] item by indentation: an item starts at
// its "- " line and runs through the following lines that are indented deeper
// than the dash. Comments/blank lines at or left of the dash indent (docs,
// commented-out examples) are outside every span and survive add/remove.
func (f *devicesFile) computeSpans() {
	items := f.seq.Content
	blockEnd := f.blockEnd()
	for _, it := range items {
		start := it.Line - 1
		dash := indentOf(f.lines[start])
		end := start + 1
		for end < blockEnd {
			l := f.lines[end]
			if isBlank(l) {
				// blank line: part of the item only if deeper content follows before a boundary
				j := end
				for j < blockEnd && isBlank(f.lines[j]) {
					j++
				}
				if j < blockEnd && !isComment(f.lines[j]) && indentOf(f.lines[j]) > dash && !isDashAt(f.lines[j], dash) {
					end = j
					continue
				}
				break
			}
			if isDashAt(l, dash) || indentOf(l) <= dash {
				break
			}
			end++
		}
		f.itemSpans = append(f.itemSpans, span{start, end})
	}
}

func isDashAt(line string, indent int) bool {
	if indentOf(line) != indent {
		return false
	}
	t := line[indent:]
	return t == "-" || strings.HasPrefix(t, "- ")
}

func nodeField(item *yaml.Node, key string) string {
	if item.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(item.Content); i += 2 {
		if item.Content[i].Value == key {
			return item.Content[i+1].Value
		}
	}
	return ""
}

// itemIndent is the column (0-based) of "- " for device items.
func (f *devicesFile) itemIndent() int {
	if len(f.itemSpans) > 0 {
		return indentOf(f.lines[f.itemSpans[0].start])
	}
	return 2
}

// quoteStrings double-quotes plain string scalars used as values (not mapping keys),
// matching config.example.yaml style.
func quoteStrings(n *yaml.Node) {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			quoteStrings(n.Content[i+1])
		}
	case yaml.SequenceNode, yaml.DocumentNode:
		for _, c := range n.Content {
			quoteStrings(c)
		}
	case yaml.ScalarNode:
		if n.Tag == "!!str" && n.Style == 0 {
			n.Style = yaml.DoubleQuotedStyle
		}
	}
}

func renderItem(v any, indent int) ([]string, error) {
	var node yaml.Node
	if err := node.Encode(v); err != nil {
		return nil, err
	}
	quoteStrings(&node)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&node); err != nil {
		return nil, err
	}
	_ = enc.Close()
	body := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	pad := strings.Repeat(" ", indent)
	out := make([]string, 0, len(body))
	for i, l := range body {
		if i == 0 {
			out = append(out, pad+"- "+l)
		} else {
			out = append(out, pad+"  "+l)
		}
	}
	return out, nil
}

func (f *devicesFile) insertLines(at int, ins []string) {
	rest := append([]string(nil), f.lines[at:]...)
	f.lines = append(append(f.lines[:at:at], ins...), rest...)
}

// AppendDevice adds dev as the last item of devices[].
func (f *devicesFile) AppendDevice(dev DeviceConfig) error {
	item, err := renderItem(dev, f.itemIndent())
	if err != nil {
		return err
	}
	return f.appendItem(item)
}

// appendItem adds pre-rendered item lines as the last item of the section list.
func (f *devicesFile) appendItem(item []string) error {
	if f.keyIdx < 0 {
		// no devices key: add one at the end
		if len(f.lines) > 0 && !isBlank(f.lines[len(f.lines)-1]) {
			f.lines = append(f.lines, "")
		}
		f.lines = append(f.lines, f.section+":")
		f.lines = append(f.lines, item...)
		f.trailing = true
		return f.reparse()
	}
	if f.seq == nil || len(f.seq.Content) == 0 {
		// devices: [] or devices: (null) → turn into a block list
		key := f.lines[f.keyIdx]
		if i := strings.Index(key, ":"); i >= 0 {
			rest := key[i+1:]
			comment := ""
			if j := strings.Index(rest, "#"); j >= 0 {
				comment = " " + strings.TrimSpace(rest[j:])
			}
			f.lines[f.keyIdx] = key[:i+1] + comment
		}
		f.insertLines(f.keyIdx+1, item)
		return f.reparse()
	}
	last := f.itemSpans[len(f.itemSpans)-1]
	at := last.end
	// keep blank lines that separate the list from following comments after the new item
	for at > last.start && isBlank(f.lines[at-1]) {
		at--
	}
	f.insertLines(at, item)
	return f.reparse()
}

// RemoveItem deletes the list item whose key field equals id. Returns false if absent.
func (f *devicesFile) RemoveItem(key, id string) bool {
	if f.seq == nil {
		return false
	}
	for k, it := range f.seq.Content {
		if nodeField(it, key) != id {
			continue
		}
		sp := f.itemSpans[k]
		if sp.start > sp.end || sp.end > len(f.lines) {
			return false
		}
		f.lines = append(f.lines[:sp.start:sp.start], f.lines[sp.end:]...)
		_ = f.reparse()
		return true
	}
	return false
}

// WriteFileAtomic writes data to a temp file in the same directory and renames it over path.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// AppendDeviceToFile appends dev to devices[] in the YAML file at path,
// editing only that block (comments and other sections are preserved byte for
// byte). The result is validated with Parse before it replaces the file.
func AppendDeviceToFile(path string, dev DeviceConfig) error {
	f, err := loadDevicesFile(path)
	if err != nil {
		return err
	}
	if err := f.AppendDevice(dev); err != nil {
		return err
	}
	return commitDevicesFile(path, f)
}

// RemoveDeviceFromFile removes deviceId from devices[] in the YAML file at path.
// found is false if the file has no such device (file untouched).
func RemoveDeviceFromFile(path string, deviceID string) (found bool, err error) {
	f, err := loadDevicesFile(path)
	if err != nil {
		return false, err
	}
	if !f.RemoveItem("deviceId", deviceID) {
		return false, nil
	}
	return true, commitDevicesFile(path, f)
}

func commitDevicesFile(path string, f *devicesFile) error {
	data := f.bytes()
	if _, err := Parse(data); err != nil {
		return fmt.Errorf("edited config would be invalid: %w", err)
	}
	return WriteFileAtomic(path, data)
}

// AppendPlatformToFile appends p to platforms[] in the YAML file at path,
// editing only that block (comments and other sections are preserved byte for
// byte). The result is validated with Parse before it replaces the file.
func AppendPlatformToFile(path string, p PlatformConfig) error {
	f, err := loadListFile(path, "platforms")
	if err != nil {
		return err
	}
	item, err := renderItem(p, f.itemIndent())
	if err != nil {
		return err
	}
	if err := f.appendItem(item); err != nil {
		return err
	}
	return commitDevicesFile(path, f)
}

// RemovePlatformFromFile removes the platforms[] item with the given id.
// found is false if the file has no such platform (file untouched).
func RemovePlatformFromFile(path string, id string) (found bool, err error) {
	f, err := loadListFile(path, "platforms")
	if err != nil {
		return false, err
	}
	if !f.RemoveItem("id", id) {
		return false, nil
	}
	return true, commitDevicesFile(path, f)
}
