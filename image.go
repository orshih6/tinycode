package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// An image goes to the model as text too: its bytes, written in base64. A tool
// result can hold only words with many providers, so the image comes right after
// the results, in a user message.

const maxImage = 4 << 20 // bytes

type part struct {
	Type     string    `json:"type"` // "text" or "image_url"
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

func isImage(path string) bool {
	return slices.Contains([]string{".png", ".jpg", ".jpeg", ".gif", ".webp"}, strings.ToLower(filepath.Ext(path)))
}

// addImage keeps an image for the next message.
func (a *Agent) addImage(ctx context.Context, path string) error {
	info, err := a.model.info(ctx, a.model.Name)
	if err != nil {
		return err
	}
	if !info.sees() {
		// It would refuse every later request too, because the image stays in the list.
		return fmt.Errorf("the model %s cannot see images", a.model.Name)
	}
	data, err := a.settings.Sandbox.readFile(path)
	if err != nil {
		return err
	}
	if len(data) > maxImage {
		return errors.New("the image is larger than 4 MB")
	}
	kind := http.DetectContentType(data)
	if !strings.HasPrefix(kind, "image/") {
		return fmt.Errorf("%s is not an image", path)
	}
	a.images = append(a.images, "data:"+kind+";base64,"+base64.StdEncoding.EncodeToString(data))
	return nil
}

// addWithImages adds a user message with a text and all images that wait.
func (a *Agent) addWithImages(text string) {
	parts := []part{{Type: "text", Text: text}}
	for _, url := range a.images {
		parts = append(parts, part{Type: "image_url", ImageURL: &imageURL{url}})
	}
	a.images = nil
	raw, err := toJSON(map[string]any{"role": "user", "content": parts})
	if err != nil {
		panic(err) // only strings, so this cannot happen
	}
	a.messages = append(a.messages, raw)
}

// withoutImages is for a model that cannot see: it would refuse the whole list.
func withoutImages(messages []json.RawMessage) []json.RawMessage {
	var out []json.RawMessage
	for _, raw := range messages {
		var m struct {
			Role    string `json:"role"`
			Content []part `json:"content"`
		}
		if json.Unmarshal(raw, &m) == nil && len(m.Content) > 0 {
			text := ""
			for _, p := range m.Content {
				if p.Type == "text" {
					text += p.Text
				} else {
					text += "\n[an image was here]"
				}
			}
			if short, err := toJSON(Message{Role: m.Role, Content: text}); err == nil {
				raw = short
			}
		}
		out = append(out, raw)
	}
	return out
}

var imageData = regexp.MustCompile(`(data:image/[a-z]+;base64,[A-Za-z0-9+/]{20})[A-Za-z0-9+/=]+`)

func lookTool(a *Agent) Tool {
	return Tool{
		Name:          "look",
		Description:   "Look at an image file (png, jpg, gif, webp), for example a screenshot of a page that you made.",
		Params:        []Param{{Name: "path", Description: "Path of the image"}},
		NeedsApproval: outside,
		Run: func(ctx context.Context, args Args) (string, error) {
			if err := a.addImage(ctx, args["path"]); err != nil {
				return "", err
			}
			return "The image is in the next message.", nil
		},
		Title: func(args Args) string { return shortPath(args["path"]) },
	}
}
