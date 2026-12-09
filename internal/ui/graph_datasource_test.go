package ui

import (
	"context"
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
