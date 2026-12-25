package workflow

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mind-vm/gpy/adapters/thinkingcore"
	"github.com/mind-vm/thinking-core/llm"
	engine "github.com/mind-vm/thinking-core/workflow"
	"github.com/mind-vm/thinking-core/workflow/examples/rechnungsfreigabe/host"
	"github.com/mind-vm/thinking-core/workflow/flowstate"
	"github.com/mind-vm/thinking-core/workflow/migrate"
)

const envURL = "WORKFLOW_TEST_DATABASE_URL"

// newDatabase creates a migrated database for one test.
func newDatabase(t testing.TB) *pgxpool.Pool {
	t.Helper()
	admin := os.Getenv(envURL)
	if admin == "" {
		t.Skip(envURL + " is not set, see README.md")
	}
	ctx := context.Background()
	name := "gpy_" + strings.ToLower(rand.Text()[:12])
	exec := func(sql string) error {
		c, err := pgx.Connect(ctx, admin)
		if err != nil {
			return err
		}
		defer c.Close(ctx)
		_, err = c.Exec(ctx, sql)
		return err
	}
	if err := exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		if err := exec("DROP DATABASE " + name + " WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	if err := migrate.Up(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

// model answers for the two agents of the example.
type model struct{}

func (model) Name() string { return "test" }
func (m model) Stream(ctx context.Context, req llm.CompletionRequest, _ func(string)) (llm.CompletionResponse, error) {
	return m.Complete(ctx, req)
}
func (model) Complete(_ context.Context, req llm.CompletionRequest) (llm.CompletionResponse, error) {
	answer := `{ kunde: "Müller GmbH", betrag: 12500, email: "buchhaltung@mueller.example" }`
	for _, m := range req.Messages {
		if strings.Contains(m.Content, "höfliches Anschreiben") {
			answer = `{ text: "Guten Tag, anbei Ihre Rechnung." }`
		}
	}
	return llm.CompletionResponse{Content: "```javascript\nanswer(" + answer + ")\n```"}, nil
}

// books are the outside world of the example.
type books struct {
	mu              sync.Mutex
	invoices, mails []string
}

func (b *books) backend() host.Backend {
	return host.Backend{
		CreateInvoice: func(kunde string, betrag float64) (string, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.invoices = append(b.invoices, fmt.Sprintf("%s %.2f", kunde, betrag))
			return fmt.Sprintf("R-%04d", len(b.invoices)), nil
		},
		Send: func(_ context.Context, _, to, subject, _ string) error {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.mails = append(b.mails, to+": "+subject)
			return nil
		},
	}
}

// worker starts an engine with an interpreter of its own and returns what ends
// both, as the end of a process would.
func worker(t testing.TB, db *pgxpool.Pool, b *books, workers int) (*engine.Engine, func()) {
	t.Helper()
	python, err := New(Config{Funcs: []thinkingcore.Func{
		{Name: "createInvoice", Signature: "def create_invoice(rechnung: dict) -> dict"},
		{Name: "notify", Signature: "def notify(to: str, betreff: str, text: str) -> None"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	caps, effects := host.New(b.backend())
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if os.Getenv("WORKFLOW_TEST_LOG") != "" {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	e, err := engine.New(engine.Options{Pool: db, LLM: model{}, Capabilities: caps, Effects: effects, Workers: workers, Logger: log,
		Languages: map[string]engine.Language{"python": python}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.StartWorker(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e, sync.OnceFunc(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := e.StopAndCancel(ctx); err != nil {
			t.Error(err)
		}
		if err := python.Close(ctx); err != nil {
			t.Error(err)
		}
	})
}

func until(t testing.TB, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(60 * time.Second); !f(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// The example on the real engine: published, run over an approval and a
// signal, with a new process after each. Nothing may happen twice, and whoever
// watches sees the same in the diagram as with JavaScript.
func TestEngine(t *testing.T) {
	if os.Getenv(envURL) == "" {
		t.Skip(envURL + " is not set, see README.md")
	}
	states := map[string][]flowstate.State{}
	t.Run("both", func(t *testing.T) {
		var mu sync.Mutex
		for lang, code := range map[string]string{
			engine.LanguageJavaScript: read(t, engineDir, "examples", "rechnungsfreigabe", "workflow.js"),
			"python":                  read(t, "testdata", "rechnungsfreigabe", "workflow.py"),
		} {
			t.Run(lang, func(t *testing.T) {
				t.Parallel()
				s := runEngine(t, lang, code)
				mu.Lock()
				defer mu.Unlock()
				states[lang] = s
			})
		}
	})
	js, py := states[engine.LanguageJavaScript], states["python"]
	if len(js) != 3 || len(py) != 3 {
		t.Fatalf("%d and %d states", len(js), len(py))
	}
	for i, at := range []string{"/approval:finance", "/wait:signal zahlungseingang", ""} {
		for id, n := range py[i].Nodes {
			settled := n.Status == flowstate.StatusDone || n.Status == flowstate.StatusIdle || n.Status == flowstate.StatusSkipped
			if waits := !settled; waits != (at != "" && strings.HasSuffix(id, at)) {
				t.Errorf("state %d: %s is %s", i, id, n.Status)
			}
		}
		same(t, plainState(t, js[i]), plainState(t, py[i]))
	}
}

// plainState is a state without what differs from run to run.
func plainState(t *testing.T, s flowstate.State) any {
	t.Helper()
	nodes := map[string]string{}
	for id, n := range s.Nodes {
		nodes[id] = n.Status
	}
	b, err := json.Marshal(map[string]any{"nodes": nodes, "edges": s.Edges})
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func runEngine(t *testing.T, lang, code string) (states []flowstate.State) {
	db := newDatabase(t)
	ctx := context.Background()
	b := &books{}
	e, stop := worker(t, db, b, 4)
	defer func() { stop() }()
	tenant, _, err := e.CreateTenant(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"klassifizieren", "anschreiben"} {
		var d struct {
			Description, Model string
			System             string          `json:"system_prompt"`
			Schema             json.RawMessage `json:"output_schema"`
		}
		if err := json.Unmarshal([]byte(read(t, engineDir, "examples", "rechnungsfreigabe", name+".json")), &d); err != nil {
			t.Fatal(err)
		}
		if _, err := e.PutDefinition(ctx, tenant.ID, engine.Definition{ID: name, Description: d.Description, Model: d.Model, SystemPrompt: d.System, OutputSchema: d.Schema}); err != nil {
			t.Fatal(err)
		}
	}
	def := engine.Definition{ID: "rechnungsfreigabe", Kind: engine.KindWorkflow, Language: lang, Code: code,
		Agents: map[string]int{"klassifizieren": 1, "anschreiben": 1}, Packs: []string{"createInvoice", "notify"}, AllowIrreversible: []string{"notify"}}
	bad := def
	bad.Code = strings.Replace(bad.Code, `agent("klassifizieren"`, `agent("raten"`, 1)
	if _, err := e.PutDefinition(ctx, tenant.ID, bad); err == nil || !strings.Contains(err.Error(), `agent("raten") names an agent this workflow does not declare`) {
		t.Errorf("published: %v", err)
	}
	put, err := e.PutDefinition(ctx, tenant.ID, def)
	if err != nil || fmt.Sprint(put.Signals) != "[zahlungseingang]" {
		t.Fatal(put.Signals, err)
	}
	a, err := e.Start(ctx, tenant.ID, engine.StartSpec{Definition: "rechnungsfreigabe", Input: json.RawMessage(`{"auftrag": "Müller GmbH bestellt für 12500 EUR, Rechnung an buchhaltung@mueller.example"}`)})
	if err != nil {
		t.Fatal(err)
	}
	status := func(want engine.Status) func() bool {
		return func() bool {
			x, err := e.Get(ctx, tenant.ID, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			if x.Status == engine.StatusFailed && want != x.Status {
				t.Fatal(x.Failure)
			}
			a = x
			return x.Status == want
		}
	}
	watch := func() {
		s, err := e.FlowState(ctx, tenant.ID, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		states = append(states, s)
	}
	var open []engine.Approval
	until(t, "the approval", func() bool {
		if open, err = e.Approvals(ctx, tenant.ID, "pending"); err != nil {
			t.Fatal(err)
		}
		return len(open) == 1
	})
	until(t, "the wait for the approval", status(engine.StatusWaiting))
	watch()
	stop()
	if len(b.invoices) != 0 {
		t.Error("booked before the approval")
	}
	e, stop = worker(t, db, b, 4)
	if err := e.Decide(ctx, tenant.ID, open[0].ID, engine.Decision{Approve: true, Actor: engine.Actor{Name: "Ada", Roles: []string{"finance"}}}); err != nil {
		t.Fatal(err)
	}
	until(t, "the mail", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.mails) == 1 })
	until(t, "the wait for the payment", status(engine.StatusWaiting))
	watch()
	stop()
	e, stop = worker(t, db, b, 4)
	if _, err := e.Signal(ctx, tenant.ID, engine.SignalSpec{Definition: "rechnungsfreigabe", Key: "R-0001", Name: "zahlungseingang", Payload: json.RawMessage(`{"betrag": 12500}`)}); err != nil {
		t.Fatal(err)
	}
	until(t, "the end", status(engine.StatusCompleted))
	watch()
	if a.Output == nil || *a.Output != `{"status":"bezahlt","rechnung":"R-0001"}` {
		t.Errorf("output %v", a.Output)
	}
	stop()
	if fmt.Sprint(b.invoices, b.mails) != "[Müller GmbH 12500.00] [buchhaltung@mueller.example: Rechnung R-0001]" {
		t.Errorf("%q %q", b.invoices, b.mails)
	}
	return states
}

// Many workflows at the same time, each with one wait in the middle. The engine
// takes new jobs about once a second, so this measures it and not the language,
// unless a language is much slower.
func BenchmarkEngine(b *testing.B) {
	const instances = 50
	for lang, code := range map[string]string{
		"javascript": `stage("a"); const r = createInvoice({ kunde: "x", betrag: input }); signal("go"); stage("b"); return r.id;`,
		"python":     "from workflow import signal, stage\ndef workflow(input):\n    stage(\"a\")\n    r = create_invoice({\"kunde\": \"x\", \"betrag\": input})\n    signal(\"go\")\n    stage(\"b\")\n    return r[\"id\"]\n",
	} {
		b.Run(lang, func(b *testing.B) {
			ctx := context.Background()
			db := newDatabase(b)
			e, stop := worker(b, db, &books{}, 16)
			defer stop()
			tenant, _, err := e.CreateTenant(ctx, "acme")
			if err != nil {
				b.Fatal(err)
			}
			if _, err := e.PutDefinition(ctx, tenant.ID, engine.Definition{ID: "w", Kind: engine.KindWorkflow, Language: map[string]string{"python": "python"}[lang], Code: code, Packs: []string{"createInvoice"}}); err != nil {
				b.Fatal(err)
			}
			count := func(status engine.Status) int {
				var n int
				if err := db.QueryRow(ctx, `SELECT count(*) FROM agents WHERE status = $1`, status).Scan(&n); err != nil {
					b.Fatal(err)
				}
				return n
			}
			done := 0
			for b.Loop() {
				var ids []string
				for i := range instances {
					a, err := e.Start(ctx, tenant.ID, engine.StartSpec{Definition: "w", Input: json.RawMessage(fmt.Sprint(i + 1))})
					if err != nil {
						b.Fatal(err)
					}
					ids = append(ids, a.ID)
				}
				until(b, "all wait", func() bool { return count(engine.StatusWaiting) == instances })
				for _, id := range ids {
					if _, err := e.Signal(ctx, tenant.ID, engine.SignalSpec{InstanceID: id, Name: "go", Payload: json.RawMessage(`{}`)}); err != nil {
						b.Fatal(err)
					}
				}
				done += instances
				until(b, "all end", func() bool { return count(engine.StatusCompleted) == done })
			}
			b.ReportMetric(float64(b.Elapsed().Milliseconds())/float64(done), "ms/workflow")
		})
	}
}

// stubborn never comes to an answer.
type stubborn struct{ model }

func (s stubborn) Stream(ctx context.Context, q llm.CompletionRequest, _ func(string)) (llm.CompletionResponse, error) {
	return s.Complete(ctx, q)
}
func (stubborn) Complete(context.Context, llm.CompletionRequest) (llm.CompletionResponse, error) {
	return llm.CompletionResponse{Content: "```javascript\nlog(1)\n```"}, nil
}

// An agent that uses up its turns is paused and does not fail. With a timeout
// the workflow goes on.
func TestEngineAgentOutOfTurns(t *testing.T) {
	db := newDatabase(t)
	ctx := context.Background()
	e, err := engine.New(engine.Options{Pool: db, LLM: stubborn{}, Workers: 2, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Languages: map[string]engine.Language{"python": newPython(t, Config{})}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.StartWorker(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if err := e.StopAndCancel(ctx); err != nil {
			t.Error(err)
		}
	}()
	tenant, _, err := e.CreateTenant(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.PutDefinition(ctx, tenant.ID, engine.Definition{ID: "a", Model: "m", SystemPrompt: "x", Limits: engine.Limits{MaxIterations: 1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PutDefinition(ctx, tenant.ID, engine.Definition{ID: "w", Kind: engine.KindWorkflow, Language: "python", Agents: map[string]int{"a": 1}, Code: `from workflow import WorkflowTimeout, agent
def workflow(input):
    try:
        return agent("a", "x", timeout="3s")
    except WorkflowTimeout:
        return "went on"
`}); err != nil {
		t.Fatal(err)
	}
	a, err := e.Start(ctx, tenant.ID, engine.StartSpec{Definition: "w", Input: json.RawMessage(`null`)})
	if err != nil {
		t.Fatal(err)
	}
	paused := false
	until(t, "the workflow to go on", func() bool {
		if list, err := e.Agents(ctx, tenant.ID, engine.StatusPaused); err == nil && len(list) == 1 {
			paused = true
		}
		if a, err = e.Get(ctx, tenant.ID, a.ID); err != nil {
			t.Fatal(err)
		}
		return a.Status == engine.StatusCompleted || a.Status == engine.StatusFailed
	})
	if !paused || a.Output == nil || *a.Output != `"went on"` {
		t.Errorf("paused %v, %s %v %s", paused, a.Status, a.Output, a.Failure)
	}
}
