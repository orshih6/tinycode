package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ModelInfo is what OpenRouter says about a model.
type ModelInfo struct {
	ID           string `json:"id"`
	Context      int    `json:"context_length"`
	Architecture struct {
		Input []string `json:"input_modalities"`
	} `json:"architecture"`
	Pricing struct {
		Input  string `json:"prompt"` // dollars for one token
		Output string `json:"completion"`
	} `json:"pricing"`
}

func (i ModelInfo) sees() bool { return slices.Contains(i.Architecture.Input, "image") }

func (i ModelInfo) String() string {
	price := func(text string) float64 {
		dollars, _ := strconv.ParseFloat(text, 64)
		return dollars * 1e6
	}
	text := fmt.Sprintf("%s  $%.2f in, $%.2f out for 1M tokens, context %dk", i.ID, price(i.Pricing.Input), price(i.Pricing.Output), i.Context/1000)
	if i.sees() {
		text += ", sees images"
	}
	return text
}

// models asks for all models that can use tools. The answer is kept.
func (m *Model) models(ctx context.Context) ([]ModelInfo, error) {
	if m.known != nil {
		return m.known, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	url := strings.TrimSuffix(m.URL, "/chat/completions") + "/models?supported_parameters=tools"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var list struct {
		Data []ModelInfo `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil || len(list.Data) == 0 {
		return nil, fmt.Errorf("OpenRouter did not send its list of models: %s", resp.Status)
	}
	m.known = list.Data
	return m.known, nil
}

func (m *Model) info(ctx context.Context, name string) (ModelInfo, error) {
	all, err := m.models(ctx)
	if err != nil {
		return ModelInfo{}, err
	}
	i := slices.IndexFunc(all, func(i ModelInfo) bool { return i.ID == name })
	if i < 0 {
		return ModelInfo{}, fmt.Errorf("OpenRouter has no model %q that can use tools", name)
	}
	return all[i], nil
}

// changeModel is /model. The chat goes on: the new model gets the same list.
func (a *Agent) changeModel(ctx context.Context, name string) error {
	if name == "" {
		name = a.model.Name
	}
	info, err := a.model.info(ctx, name)
	if err != nil {
		all, listErr := a.model.models(ctx)
		if listErr != nil {
			return listErr
		}
		var found []ModelInfo // a part of the name is enough if only one model has it
		for _, i := range all {
			if strings.Contains(i.ID, strings.ToLower(name)) && !strings.HasSuffix(i.ID, ":batch") {
				found = append(found, i)
			}
			if strings.HasSuffix(i.ID, "/"+strings.ToLower(name)) { // the full name, only without the company
				found = []ModelInfo{i}
				break
			}
		}
		if len(found) == 0 {
			return err
		}
		if len(found) > 1 {
			for _, i := range found[:min(len(found), 15)] {
				a.screen.Print(i.String())
			}
			a.screen.Note(fmt.Sprintf("%d models have %q in the name; write more of it", len(found), name))
			return nil
		}
		info, name = found[0], found[0].ID
	}
	if name != a.model.Name {
		// A model's saved reasoning is only for itself, and not every model can see.
		clean := func(messages []json.RawMessage) []json.RawMessage {
			if !info.sees() {
				messages = withoutImages(messages)
			}
			return withoutReasoning(messages)
		}
		a.messages = clean(a.messages)
		for i := range a.points { // /rewind brings these lists back
			a.points[i].messages = clean(a.points[i].messages)
		}
		a.model.Name = name
		a.screen.Note("from now on this chat uses:")
	}
	a.screen.Print(info.String())
	return nil
}
