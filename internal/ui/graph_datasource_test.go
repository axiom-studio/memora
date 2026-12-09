package ui

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/axiom-studio/memora/pkg/types"
	"github.com/axiom-studio/memora/pkg/types/api"
)

// graphFixture builds a real workspace with a chain plan → spec → notes
// (references edges) on the sqlite-backed data source and returns the
// memory ids by name.
func graphFixture(t *testing.T) (*ServiceDataSource, string, map[string]string) {
	t.Helper()
	ds, svc := realDataSource(t)
	ctx := context.Background()
	ws := &types.Workspace{Name: "graph"}
	if err := svc.Metadata.CreateWorkspace(ctx, ws); err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	ids := map[string]string{}
	for name, req := range map[string]api.ImprintRequest{
		"plan":  {Content: "plan body", Tags: map[string]string{"title": "Launch plan — Q1"}},
		"spec":  {Content: "## Storage spec\n\ndetails", Tags: nil},
		"notes": {Content: "notes", Tags: map[string]string{"source_filename": "meeting-notes.md"}},
	} {
		m, err := ds.ImprintMemory(ctx, ws.ID, req)
		if err != nil {
			t.Fatalf("ImprintMemory %s: %v", name, err)
		}
		ids[name] = m.ID
	}
	for _, pair := range [][2]string{{"plan", "spec"}, {"spec", "notes"}} {
		if _, err := ds.LinkEdge(ctx, ws.ID, ids[pair[0]], ids[pair[1]], string(types.EdgeTypeReferences)); err != nil {
			t.Fatalf("LinkEdge %v: %v", pair, err)
		}
	}
	return ds, ws.ID, ids
}

func labelsByID(g *GraphData) map[string]string {
	out := map[string]string{}
	for _, n := range g.Nodes {
		out[n.ID] = n.Label
	}
	return out
}

// The graph used to label every node with a truncated UUID (#5704).
func TestGraphData_NodesAreLabelledWithMemoryNames(t *testing.T) {
	ds, ws, ids := graphFixture(t)
	g, err := ds.GraphData(context.Background(), ws, "", 2)
	if err != nil {
		t.Fatalf("GraphData: %v", err)
	}
	got := labelsByID(g)
	for name, want := range map[string]string{
		"plan":  "Launch plan — Q1", // title tag
		"spec":  "Storage spec",     // first heading of the content
		"notes": "meeting-notes.md", // uploaded file name
	} {
		if got[ids[name]] != want {
			t.Errorf("%s: label = %q, want %q", name, got[ids[name]], want)
		}
	}
}

// Traverse used to draw every edge from the seed, so plan→notes appeared
// although only plan→spec→notes exists (#5704).
func TestGraphTraverse_EdgesKeepTheirRealEndpoints(t *testing.T) {
	ds, ws, ids := graphFixture(t)
	g, err := ds.GraphTraverse(context.Background(), ws, ids["plan"], "out", nil, 2)
	if err != nil {
		t.Fatalf("GraphTraverse: %v", err)
	}
	got := map[[2]string]bool{}
	for _, e := range g.Edges {
		got[[2]string{e.Source, e.Target}] = true
	}
	want := map[[2]string]bool{{ids["plan"], ids["spec"]}: true, {ids["spec"], ids["notes"]}: true}
	if len(got) != len(want) {
		t.Fatalf("edges = %v, want plan→spec and spec→notes", g.Edges)
	}
	for k := range want {
		if !got[k] {
			t.Errorf("missing edge %s→%s; got %v", k[0], k[1], g.Edges)
		}
	}
	if l := labelsByID(g)[ids["notes"]]; l != "meeting-notes.md" {
		t.Errorf("depth-2 node label = %q, want the memory name", l)
	}
}

func TestMemoryName_FallsBackAndClipsByRunes(t *testing.T) {
	long := "Ünïcödé title that is clearly longer than forty-eight characters in total"
	for _, tc := range []struct {
		m    types.Memory
		want string
	}{
		{types.Memory{ID: "0b32159a-5184-42a9-9fe5-e919c2b605c9", Tags: map[string]string{"title": long}}, string([]rune(long)[:47]) + "…"},
		{types.Memory{ID: "0b32159a-5184-42a9-9fe5-e919c2b605c9", Tags: map[string]string{"name": "  Named  "}}, "Named"},
		{types.Memory{ID: "0b32159a-5184-42a9-9fe5-e919c2b605c9", Content: "\n\n  ### Deep heading\nbody"}, "Deep heading"},
		{types.Memory{ID: "0b32159a-5184-42a9-9fe5-e919c2b605c9"}, "0b32159…"},
	} {
		if got := memoryName(&tc.m); got != tc.want {
			t.Errorf("memoryName(%+v) = %q, want %q", tc.m.Tags, got, tc.want)
		}
	}
}

// queryGraph calls the graph query endpoint and decodes its answer.
func queryGraph(t *testing.T, h *Handler, params url.Values) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	h.handleGraphQuery(w, httptest.NewRequest("GET", "/ui/api/graph/query?"+params.Encode(), nil))
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return w.Code, out
}

// The graph query returns the memories recall pulls in, ranked from 1,
// one entry per memory even when several of its cells match, and only
// matching memories (#5705).
func TestGraphQuery_RanksMemoriesOncePerMemory(t *testing.T) {
	ds, svc := realDataSource(t)
	ctx := context.Background()
	ws := &types.Workspace{Name: "query"}
	if err := svc.Metadata.CreateWorkspace(ctx, ws); err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	ids := map[string]string{}
	for name, content := range map[string]string{
		"twice": "# Peers\n\nfederation peer key rotation\n\n# More\n\nthe peer key is sealed",
		"once":  "a note that mentions the peer key once",
		"none":  "unrelated text about chunkers",
	} {
		m, err := ds.ImprintMemory(ctx, ws.ID, api.ImprintRequest{Content: content, ChunkerID: "markdown"})
		if err != nil {
			t.Fatalf("ImprintMemory %s: %v", name, err)
		}
		ids[name] = m.ID
	}
	h := mustHandler(t)
	h.SetDataSource(ds)

	code, out := queryGraph(t, h, url.Values{"ws": {ws.ID}, "q": {"peer key"}, "mode": {"keyword"}})
	if code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	hits, _ := out["hits"].([]any)
	got := map[string]int{}
	for i, x := range hits {
		hit := x.(map[string]any)
		id := hit["memory_id"].(string)
		if _, dup := got[id]; dup {
			t.Fatalf("memory %s listed twice: %v", id, hits)
		}
		if int(hit["rank"].(float64)) != i+1 {
			t.Errorf("hit %d has rank %v", i, hit["rank"])
		}
		got[id] = i + 1
	}
	if got[ids["twice"]] == 0 || got[ids["once"]] == 0 {
		t.Errorf("both matching memories should be pulled in; got %v (ids %v)", got, ids)
	}
	if got[ids["none"]] != 0 {
		t.Errorf("the non-matching memory was pulled in: %v", got)
	}
}

func TestGraphQuery_RejectsBadInput(t *testing.T) {
	ds, _ := realDataSource(t)
	h := mustHandler(t)
	h.SetDataSource(ds)
	ws := "65727904-2abe-4a88-a7a5-853476162254"
	for name, params := range map[string]url.Values{
		"no query": {"ws": {ws}, "q": {"   "}},
		"bad mode": {"ws": {ws}, "q": {"peer"}, "mode": {"lookup"}},
		"too long": {"ws": {ws}, "q": {strings.Repeat("a", 501)}},
		"no ws":    {"q": {"peer"}},
	} {
		if code, out := queryGraph(t, h, params); code != 400 || out["error"] == nil {
			t.Errorf("%s: got %d %v, want 400 with an error", name, code, out)
		}
	}
}
