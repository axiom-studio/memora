package ui

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"reflect"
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

// Boolean graph queries keep only the memories whose content satisfies the
// expression, and every hit carries its strength for the colour scale
// (#5707).
func TestGraphQuery_BooleanExpressionsFilterMemories(t *testing.T) {
	ds, svc := realDataSource(t)
	ctx := context.Background()
	ws := &types.Workspace{Name: "boolean"}
	if err := svc.Metadata.CreateWorkspace(ctx, ws); err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	names := map[string]string{}
	for name, content := range map[string]string{
		"keySecret": "the peer key and the shared secret rotate together; peer key peer key",
		"keyOnly":   "a peer key on its own",
		"secret":    "a shared secret on its own",
		"testKey":   "peer key used in test data only",
	} {
		m, err := ds.ImprintMemory(ctx, ws.ID, api.ImprintRequest{Content: content})
		if err != nil {
			t.Fatalf("ImprintMemory %s: %v", name, err)
		}
		names[m.ID] = name
	}
	h := mustHandler(t)
	h.SetDataSource(ds)

	run := func(q, match string) ([]string, []map[string]any) {
		t.Helper()
		code, out := queryGraph(t, h, url.Values{"ws": {ws.ID}, "q": {q}, "mode": {"keyword"}, "match": {match}})
		if code != 200 {
			t.Fatalf("%q: status %d: %v", q, code, out)
		}
		var got []string
		var hits []map[string]any
		for _, x := range out["hits"].([]any) {
			hit := x.(map[string]any)
			got = append(got, names[hit["memory_id"].(string)])
			hits = append(hits, hit)
		}
		return got, hits
	}
	set := func(xs []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range xs {
			m[x] = true
		}
		return m
	}

	for _, tc := range []struct {
		q, match string
		want     []string
	}{
		{"key AND secret", "any", []string{"keySecret"}},
		{`"peer key" NOT "test data"`, "any", []string{"keySecret", "keyOnly"}},
		{"secret OR (key -peer)", "any", []string{"keySecret", "secret"}},
		{"key secret", "all", []string{"keySecret"}},
	} {
		got, _ := run(tc.q, tc.match)
		if !reflect.DeepEqual(set(got), set(tc.want)) || len(got) != len(tc.want) {
			t.Errorf("%q (match=%s) = %v, want %v", tc.q, tc.match, got, tc.want)
		}
	}

	// A plain query keeps the ranked any-word recall: every memory with
	// "key" or "secret" comes back, best first, spread over the colour
	// scale from the best (1) to the weakest (0).
	got, hits := run("key secret", "any")
	if len(got) != 4 {
		t.Fatalf("plain query = %v, want all four memories", got)
	}
	prev := 2.0
	for i, hit := range hits {
		s := hit["strength"].(float64)
		if i == 0 && s != 1 {
			t.Errorf("best hit strength = %v, want 1", s)
		}
		if s < 0 || s > 1 || s > prev {
			t.Errorf("hit %d strength %v is outside 0..1 or above the hit before it (%v)", i, s, prev)
		}
		prev = s
	}
	if s := hits[len(hits)-1]["strength"].(float64); s != 0 {
		t.Errorf("weakest hit strength = %v, want 0", s)
	}
}

func TestGraphQuery_BooleanTopKAndBadExpressions(t *testing.T) {
	ds, svc := realDataSource(t)
	ctx := context.Background()
	ws := &types.Workspace{Name: "boolean-k"}
	if err := svc.Metadata.CreateWorkspace(ctx, ws); err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	for i := 0; i < 5; i++ {
		if _, err := ds.ImprintMemory(ctx, ws.ID, api.ImprintRequest{Content: "peer key note " + strings.Repeat("peer ", i)}); err != nil {
			t.Fatalf("ImprintMemory: %v", err)
		}
	}
	h := mustHandler(t)
	h.SetDataSource(ds)

	code, out := queryGraph(t, h, url.Values{"ws": {ws.ID}, "q": {"peer AND key"}, "mode": {"keyword"}, "k": {"2"}})
	if code != 200 || len(out["hits"].([]any)) != 2 || out["boolean"] != true {
		t.Errorf("top 2 of a boolean query: got %d %v", code, out)
	}
	for _, q := range []string{"NOT peer", "(peer", "peer AND"} {
		if code, out := queryGraph(t, h, url.Values{"ws": {ws.ID}, "q": {q}}); code != 400 || out["error"] == nil {
			t.Errorf("%q: got %d %v, want 400 with an error", q, code, out)
		}
	}
}

// A boolean query must see a memory's whole content, not recall's default
// 64 KiB excerpt: on a prefix, a term past the cut is missed and a NOT on
// it wrongly passes (#5707 QA). "big" puts its words past 64 KiB; "huge"
// past recall's 1 MiB content maximum, so it is checked on a reload.
func TestGraphQuery_BooleanSeesTheWholeMemory(t *testing.T) {
	ds, svc := realDataSource(t)
	ctx := context.Background()
	ws := &types.Workspace{Name: "boolean-big"}
	if err := svc.Metadata.CreateWorkspace(ctx, ws); err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	filler := strings.Repeat("memora filler text line\n", 3000) // ~72 KiB
	names := map[string]string{}
	for name, content := range map[string]string{
		"big":   filler + "the agentregistry is asymmetrical\n",
		"huge":  strings.Repeat(filler, 16) + "the agentregistry is asymmetrical\n", // ~1.15 MiB
		"small": "memora agentregistry note",
	} {
		m, err := ds.ImprintMemory(ctx, ws.ID, api.ImprintRequest{Content: content})
		if err != nil {
			t.Fatalf("ImprintMemory %s: %v", name, err)
		}
		names[m.ID] = name
	}
	h := mustHandler(t)
	h.SetDataSource(ds)

	for _, tc := range []struct {
		q, match string
		want     []string
	}{
		{"agentregistry", "all", []string{"big", "huge", "small"}},
		{`"agentregistry is asymmetrical"`, "any", []string{"big", "huge"}},
		{"memora AND agentregistry", "any", []string{"big", "huge", "small"}},
		{"memora NOT asymmetrical", "any", []string{"small"}},
		{"memora -asymmetrical", "any", []string{"small"}},
	} {
		code, out := queryGraph(t, h, url.Values{"ws": {ws.ID}, "q": {tc.q}, "mode": {"keyword"}, "match": {tc.match}, "k": {"50"}})
		if code != 200 {
			t.Fatalf("%q: status %d: %v", tc.q, code, out)
		}
		got := map[string]bool{}
		for _, x := range out["hits"].([]any) {
			got[names[x.(map[string]any)["memory_id"].(string)]] = true
		}
		want := map[string]bool{}
		for _, n := range tc.want {
			want[n] = true
		}
		if !reflect.DeepEqual(got, want) || out["unevaluated"] != float64(0) {
			t.Errorf("%q (match=%s) = %v (unevaluated %v), want %v", tc.q, tc.match, got, out["unevaluated"], tc.want)
		}
	}
}
