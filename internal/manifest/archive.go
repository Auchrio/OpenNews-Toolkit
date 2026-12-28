package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

// Archive is a parsed OpenNews archive file: either a JSON array of story
// objects or an object with a "stories" array.
type Archive struct {
	Stories []Story
	Object  bool
	Extra   map[string]json.RawMessage
}

// ParseArchive decodes an archive file (JSON array of stories or an object
// with a "stories" array).
func ParseArchive(data []byte) (*Archive, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("archive: expected a JSON array or object")
	}
	switch trimmed[0] {
	case '[':
		var list []json.RawMessage
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("archive: invalid JSON: %w", err)
		}
		a := &Archive{Stories: make([]Story, 0, len(list))}
		for i, item := range list {
			story, err := parseStoryRaw(item, "")
			if err != nil {
				return nil, fmt.Errorf("archive: story %d: %w", i, err)
			}
			a.Stories = append(a.Stories, story)
		}
		return a, nil
	case '{':
		var top map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &top); err != nil {
			return nil, fmt.Errorf("archive: invalid JSON: %w", err)
		}
		a := &Archive{Stories: make([]Story, 0), Object: true, Extra: make(map[string]json.RawMessage)}
		if raw, ok := top["stories"]; ok && !isJSONNull(raw) {
			var list []json.RawMessage
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, fmt.Errorf("archive: stories must be an array: %w", err)
			}
			a.Stories = make([]Story, 0, len(list))
			for i, item := range list {
				story, err := parseStoryRaw(item, "")
				if err != nil {
					return nil, fmt.Errorf("archive: story %d: %w", i, err)
				}
				a.Stories = append(a.Stories, story)
			}
		}
		for key, raw := range top {
			if key == "stories" {
				continue
			}
			a.Extra[key] = raw
		}
		return a, nil
	default:
		return nil, fmt.Errorf("archive: expected a JSON array or object")
	}
}

// MarshalIndent serializes the archive with the same outer shape it was parsed
// from, preserving unknown story and object fields.
func (a *Archive) MarshalIndent() ([]byte, error) {
	storyList := make([]json.RawMessage, 0, len(a.Stories))
	for i := range a.Stories {
		raw, err := a.Stories[i].marshalRaw()
		if err != nil {
			return nil, err
		}
		storyList = append(storyList, raw)
	}
	storiesRaw, err := json.Marshal(storyList)
	if err != nil {
		return nil, err
	}
	var compact []byte
	if a.Object {
		out := make(map[string]json.RawMessage)
		for key, raw := range a.Extra {
			if key != "stories" && raw != nil {
				out[key] = raw
			}
		}
		out["stories"] = storiesRaw
		compact, err = json.Marshal(out)
	} else {
		compact = storiesRaw
	}
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, compact, "", "  "); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// ArchiveBaseDir returns the slash-separated directory (relative to the source
// root) that relative story links inside archiveRel resolve against.
func ArchiveBaseDir(archiveRel string) string {
	dir := path.Dir(archiveRel)
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}

// LocalSubSourceName returns the immediate subdirectory name when ref points at
// a sub-source manifest (for example "./nyt/manifest.json" or "./nyt/"), and
// "" otherwise.
func LocalSubSourceName(ref string) string {
	if !IsLocalRelativeRef(ref) {
		return ""
	}
	base := stripQueryAndFragment(strings.TrimSpace(ref))
	base = strings.ReplaceAll(base, "\\", "/")
	base = strings.TrimSuffix(base, ".encrypted")
	base = strings.Trim(base, "/")
	base = strings.TrimPrefix(base, "./")
	if base == "" || base == "." || base == "manifest.json" {
		return ""
	}
	if strings.HasSuffix(base, "/manifest.json") {
		base = strings.TrimSuffix(base, "/manifest.json")
	} else if strings.HasSuffix(strings.ToLower(base), ".json") {
		return ""
	}
	base = strings.Trim(base, "/")
	if base == "" || strings.Contains(base, "/") {
		return ""
	}
	return base
}
