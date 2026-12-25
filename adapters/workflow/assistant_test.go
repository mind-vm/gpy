package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mind-vm/thinking-core/llm"
	engine "github.com/mind-vm/thinking-core/workflow"
)

// metered counts tokens and stops for good at a limit.
type metered struct {
	llm.Client
	mu          sync.Mutex
	in, out, by int
	calls       int
}

func (m *metered) count(f func() (llm.CompletionResponse, error)) (llm.CompletionResponse, error) {
	m.mu.Lock()
	over := m.in+m.out > m.by
	m.mu.Unlock()
	if over {
		return llm.CompletionResponse{}, errors.New("the token limit of the test is reached")
	}
	r, err := f()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.in, m.out, m.calls = m.in+r.InputTokens, m.out+r.OutputTokens, m.calls+1
	return r, err
}

func (m *metered) Complete(ctx context.Context, q llm.CompletionRequest) (llm.CompletionResponse, error) {
	return m.count(func() (llm.CompletionResponse, error) { return m.Client.Complete(ctx, q) })
}

func (m *metered) Stream(ctx context.Context, q llm.CompletionRequest, f func(string)) (llm.CompletionResponse, error) {
	return m.count(func() (llm.CompletionResponse, error) { return m.Client.Stream(ctx, q, f) })
}

// Two agents on a real model build the mail example from one sentence and its
// criteria, until the engine finds the proposal ready. Costs tokens, so it runs
// only if ASSISTANT_MODEL names a model. ASSISTANT_LANGUAGE is the language of
// the draft, ASSISTANT_OUT a directory for what was written.
func TestAssistant(t *testing.T) {
	name, key := os.Getenv("ASSISTANT_MODEL"), os.Getenv("MELIOUS_API_KEY")
	if name == "" || key == "" {
		t.Skip("ASSISTANT_MODEL and MELIOUS_API_KEY are not set")
	}
	lang := os.Getenv("ASSISTANT_LANGUAGE")
	if lang == "" {
		lang = "python"
	}
	limit, _ := strconv.Atoi(os.Getenv("ASSISTANT_TOKENS"))
	if limit == 0 {
		limit = 300_000
	}
	client, err := llm.NewOpenAI(llm.Config{APIKey: key, BaseURL: "https://api.melious.ai/v1", ChatModel: name})
	if err != nil {
		t.Fatal(err)
	}
	meter := &metered{Client: client, by: limit}
	db := newDatabase(t)
	ctx := context.Background()
	caps, effects, funcs := mailHost(nil)
	e, err := engine.New(engine.Options{Pool: db, LLM: meter, Capabilities: caps, Effects: effects, Workers: 4, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Languages: map[string]engine.Language{"python": newPython(t, Config{Funcs: funcs})}, Authoring: &engine.Authoring{Packs: []string{"createComplaint", "sendMail"}, Language: lang}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.StartWorker(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		e.StopAndCancel(ctx)
	}()
	tenant, _, err := e.CreateTenant(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.CreatePrincipal(ctx, tenant.ID, "kim", []string{"kundenservice"}); err != nil {
		t.Fatal(err)
	}
	mailAgents(t, e, tenant.ID, name)
	put := func(d engine.Definition) {
		t.Helper()
		if _, err := e.PutDefinition(ctx, tenant.ID, d); err != nil {
			t.Fatal(err)
		}
	}
	put(engine.Definition{ID: "autor", Model: name, Packs: []string{engine.PackAuthor}, Limits: engine.Limits{MaxIterations: 25},
		OutputSchema: json.RawMessage(`{"type":"object","required":["fall"],"properties":{"fall":{"type":"string"},"status":{"type":"string"}}}`),
		SystemPrompt: `Du baust einen neuen Workflow im Auftrag einer Person. Die Eingabe nennt deine Aufgabe. Erledige nur sie und beende dann: Bestätigung, Szenarien und Prüfung kommen von anderen, und der Ablauf ruft dich danach wieder. Warte nie mit sleep.
"kriterien": Eröffne den Fall mit openCase, mit genau der Absicht und den Kriterien aus der Eingabe. Nenne in interface die Namen, die dein Workflow benutzen wird: agents, stages, roles, effects, signals. Schreibe noch keinen Code.
"vorschlag": Lies caseInfo() und catalog(). Schreibe den Entwurf, prüfe ihn mit checkWorkflow und simulate, bis beides stimmt, und schlage ihn dann mit proposeWorkflow vor. Szenarien schreibt ein anderer Agent. Ist ein Szenario falsch und nicht dein Entwurf, schlage den Entwurf trotzdem vor.
Beende mit answer({fall, status}).`})
	put(engine.Definition{ID: "szenarien", Model: name, Packs: []string{engine.PackAuthorScenarios}, Limits: engine.Limits{MaxIterations: 25},
		OutputSchema: json.RawMessage(`{"type":"object","required":["eingereicht"],"properties":{"eingereicht":{"type":"number"}}}`),
		SystemPrompt: `Du schreibst Szenarien für einen Workflow, dessen Code du nicht kennst. Lies caseBrief() und catalog(). Jedes Szenario nennt die Kriterien, die es belegt, und erwartet etwas Prüfbares. Zusammen decken sie jedes Kriterium und jeden Weg ab, auch Ablehnung und Fristablauf. Prüfe jedes mit checkScenario und reiche sie dann mit submitScenarios ein. Nennt die Eingabe Befunde, schreibe Szenarien, die genau diese Lücken schließen; an fehlerhaftem Code kannst du nichts ändern, dann reiche keine ein.
Beende mit answer({eingereicht}).`})
	put(engine.Definition{ID: "autorenlauf", Kind: engine.KindWorkflow, Language: "python", Code: read(t, "testdata", "autorenlauf", "workflow.py"), Agents: map[string]int{"autor": 1, "szenarien": 1}})

	var criteria []engine.Criterion
	if err := json.Unmarshal([]byte(read(t, "testdata", "kundenmail", "criteria.json")), &criteria); err != nil {
		t.Fatal(err)
	}
	texts := []string{`Das Ergebnis ist {status}: "nicht zuständig" bei anderen Mails, "offen" ohne Freigabe, "beantwortet" nach dem Senden.`}
	for _, c := range criteria {
		texts = append(texts, c.Text)
	}
	input, _ := json.Marshal(map[string]any{"definition": "kundenmail", "criteria": texts,
		"intent": "Eine Kundenmail kommt an, Eingabe {von, betreff, text}. Sie wird eingeordnet. Eine Reklamation wird als Eintrag angelegt, ein Agent entwirft die Antwort, der Kundenservice gibt sie binnen zwei Tagen frei, dann wird sie gesendet."})
	start := time.Now()
	a, err := e.Start(ctx, tenant.ID, engine.StartSpec{Definition: "autorenlauf", Input: input})
	if err != nil {
		t.Fatal(err)
	}
	boss := engine.Actor{Name: "paula", Roles: []string{engine.PublisherRole}}
	var id string
	for end := start.Add(25 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if a, err = e.Get(ctx, tenant.ID, a.ID); err != nil {
			t.Fatal(err)
		}
		if a.Status == engine.StatusCompleted || a.Status == engine.StatusFailed || a.Status == engine.StatusKilled || time.Now().After(end) {
			break
		}
		if stuck, err := e.Agents(ctx, tenant.ID, ""); err == nil && slices.ContainsFunc(stuck, func(a engine.Agent) bool { return a.Status == engine.StatusPaused || a.Status == engine.StatusSleeping }) {
			t.Log("an agent gave up or waits by itself")
			break
		}
		if cs, err := e.Cases(ctx, tenant.ID, boss, ""); id == "" && err == nil && len(cs) == 1 {
			id = cs[0].ID
			if _, err := e.ConfirmCriteria(ctx, tenant.ID, boss, id, cs[0].CriteriaHash); err != nil {
				id = "" // it was revised in between
			}
		}
	}
	var b strings.Builder
	out := ""
	if a.Output != nil {
		out = *a.Output
	}
	fmt.Fprintf(&b, "%s, %s: %s %s %s\n%d calls, %d tokens in, %d out, %s\n", name, lang, a.Status, out, a.Failure, meter.calls, meter.in, meter.out, time.Since(start).Round(time.Second))
	if id != "" {
		c, err := e.Case(ctx, tenant.ID, boss, id)
		if err != nil {
			t.Fatal(err)
		}
		ps, err := e.Proposals(ctx, tenant.ID, boss, id)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%d scenarios, %d proposals\n", len(c.Scenarios), len(ps))
		for _, p := range ps {
			fmt.Fprintf(&b, "\n== revision %d: %s %s\n", p.Revision, p.Status, p.Failure)
			if p.Check != nil {
				fmt.Fprintf(&b, "blockers: %s\nmutants: %d\n", strings.Join(p.Check.Blockers, "\n  "), len(p.Check.Mutants))
			}
			if r, err := e.Review(ctx, tenant.ID, boss, p.ID); err == nil {
				b.WriteString(r.Diff + "\n")
			}
		}
		for _, s := range c.Scenarios {
			j, _ := json.Marshal(s.Scenario)
			fmt.Fprintf(&b, "\n%s\n", j)
		}
	}
	t.Log(b.String())
	if dir := os.Getenv("ASSISTANT_OUT"); dir != "" {
		f := filepath.Join(dir, fmt.Sprintf("%s-%s-%d", strings.ReplaceAll(name, "/", "_"), lang, start.Unix()))
		write(t, f+".txt", b.String())
		var steps strings.Builder
		agents, err := e.Agents(ctx, tenant.ID, "")
		if err != nil {
			t.Log(err)
		}
		for _, x := range agents {
			ss, _ := e.Steps(ctx, tenant.ID, x.ID, 0, 200)
			fmt.Fprintf(&steps, "\n######## %s %s\n", x.DefinitionID, x.Status)
			for _, s := range ss {
				fmt.Fprintf(&steps, "\n---- %s\n%s\n", s.StepType, s.Content)
			}
		}
		write(t, f+".steps.txt", steps.String())
	}
	if !strings.Contains(out, `"ready"`) {
		t.Error("no proposal is ready")
	}
}
