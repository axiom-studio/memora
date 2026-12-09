package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/axiom-studio/memora/pkg/types/api"
)

func (h *Handler) handleGraphData(w http.ResponseWriter, r *http.Request) {
	wsID := r.URL.Query().Get("ws")
	seedMemID := strings.TrimSpace(r.URL.Query().Get("seed"))
	depthStr := r.URL.Query().Get("depth")

	if h.data == nil || wsID == "" {
		http.Error(w, `{"error":"missing workspace"}`, http.StatusBadRequest)
		return
	}

	depth, _ := strconv.Atoi(depthStr)
	if depth <= 0 {
		depth = 2
	}

	data, err := h.data.GraphData(r.Context(), wsID, seedMemID, depth)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}

func (h *Handler) handleGraphNeighbors(w http.ResponseWriter, r *http.Request) {
	wsID := r.URL.Query().Get("ws")
	memID := strings.TrimSpace(r.URL.Query().Get("memory_id"))
	direction := r.URL.Query().Get("direction")
	edgeTypesStr := strings.TrimSpace(r.URL.Query().Get("edge_types"))
	kStr := r.URL.Query().Get("k")

	if h.data == nil || wsID == "" || memID == "" {
		w.Header().Set("Content-Type", "application/json")
		http.Error(w, `{"error":"missing workspace or memory_id"}`, http.StatusBadRequest)
		return
	}

	k, _ := strconv.Atoi(kStr)
	var edgeTypes []string
	if edgeTypesStr != "" {
		edgeTypes = strings.Split(edgeTypesStr, ",")
	}

	data, err := h.data.GraphNeighbors(r.Context(), wsID, memID, direction, edgeTypes, k)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}

func (h *Handler) handleGraphTraverse(w http.ResponseWriter, r *http.Request) {
	wsID := r.URL.Query().Get("ws")
	seedMemID := strings.TrimSpace(r.URL.Query().Get("seed"))
	direction := r.URL.Query().Get("direction")
	edgeTypesStr := strings.TrimSpace(r.URL.Query().Get("edge_types"))
	depthStr := r.URL.Query().Get("depth")

	if h.data == nil || wsID == "" || seedMemID == "" {
		w.Header().Set("Content-Type", "application/json")
		http.Error(w, `{"error":"missing workspace or seed"}`, http.StatusBadRequest)
		return
	}

	depth, _ := strconv.Atoi(depthStr)
	var edgeTypes []string
	if edgeTypesStr != "" {
		edgeTypes = strings.Split(edgeTypesStr, ",")
	}

	data, err := h.data.GraphTraverse(r.Context(), wsID, seedMemID, direction, edgeTypes, depth)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}

// graphQueryHit is one memory a graph query pulled in, ranked from 1.
type graphQueryHit struct {
	MemoryID string  `json:"memory_id"`
	Rank     int     `json:"rank"`
	Score    float64 `json:"score"`
	// Strength places Score between the query's weakest (0) and best (1)
	// hits; the graph maps it onto its colour scale.
	Strength float64 `json:"strength"`
	Text     string  `json:"text"`
}

// graphQueryModes are the recall modes the graph query box offers.
var graphQueryModes = map[string]bool{"keyword": true, "vector": true, "hybrid": true}

// handleGraphQuery runs the workspace recall the API uses and returns the
// memories it pulled in, ranked best first, so the graph can highlight
// them.
func (h *Handler) handleGraphQuery(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	wsID := r.URL.Query().Get("ws")
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "hybrid"
	}
	k, _ := strconv.Atoi(r.URL.Query().Get("k"))
	if k <= 0 || k > 50 {
		k = 10
	}
	switch {
	case h.data == nil || wsID == "":
		http.Error(w, `{"error":"missing workspace"}`, http.StatusBadRequest)
		return
	case query == "":
		http.Error(w, `{"error":"enter one or more keywords"}`, http.StatusBadRequest)
		return
	case len(query) > 500:
		http.Error(w, `{"error":"query is longer than 500 characters"}`, http.StatusBadRequest)
		return
	case !graphQueryModes[mode]:
		http.Error(w, `{"error":"mode must be keyword, vector or hybrid"}`, http.StatusBadRequest)
		return
	}
	bq, err := parseBoolQuery(query, r.URL.Query().Get("match") == "all")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	var resp *api.RecallResponse
	if bq == nil {
		resp, err = h.data.Recall(r.Context(), wsID, query, mode, k)
	} else {
		// Recall the positive terms widely, then keep the memories whose
		// full content satisfies the expression.
		resp, err = h.data.RecallFull(r.Context(), wsID, api.RecallRequest{
			Query: strings.Join(bq.searchTerms(), " "), Mode: api.RecallMode(mode),
			K: graphBoolCandidates, IncludeContent: true, MaxContentBytes: graphBoolContentBytes,
		})
	}
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "query failed: " + err.Error()})
		return
	}
	// Recall already collapses to the best cell per memory, best first.
	results, unevaluated := resp.Results, 0
	if bq != nil {
		results, unevaluated = h.filterBoolHits(r.Context(), wsID, bq, resp.Results, k)
	}
	hits := make([]graphQueryHit, len(results))
	for i, hit := range results {
		hits[i] = graphQueryHit{MemoryID: hit.MemoryID, Rank: i + 1, Score: hit.Score,
			Strength: scoreStrength(hit.Score, results[0].Score, results[len(results)-1].Score), Text: hit.Text}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"mode": mode, "boolean": bq != nil, "hits": hits,
		"unevaluated": unevaluated, "degraded": resp.Degraded})
}

// filterBoolHits keeps, in recall order, up to k hits whose whole content
// satisfies bq. The expression must see all of a memory: on a prefix a
// positive term can be missed and a NOT term wrongly pass. A hit whose
// recalled content was cut (over graphBoolContentBytes, or past the
// response budget) is evaluated on the memory's full content instead;
// one that cannot be loaded is skipped and counted, never guessed.
// O(hits · content).
func (h *Handler) filterBoolHits(ctx context.Context, wsID string, bq *boolQuery, hits []api.RecallHit, k int) ([]api.RecallHit, int) {
	var out []api.RecallHit
	unevaluated := 0
	for _, hit := range hits {
		if len(out) == k {
			break
		}
		content := hit.Content
		if hit.ContentTruncated {
			m, err := h.data.GetMemory(ctx, wsID, hit.MemoryID)
			if err != nil {
				unevaluated++
				continue
			}
			content = m.Content
		}
		if bq.matches(content) {
			out = append(out, hit)
		}
	}
	return out, unevaluated
}

// graphBoolCandidates is how many memories a boolean graph query recalls
// before filtering: recall's maximum K, so the filter has the widest pool.
const graphBoolCandidates = 100

// graphBoolContentBytes asks recall for each candidate's content up to its
// hard maximum (1 MiB), so most memories are evaluated without a reload.
const graphBoolContentBytes = 1 << 20

// scoreStrength places score on a 0..1 scale between the query's weakest
// and best scores, for the graph's colour coding. Raw scores are not
// comparable across modes, and within one they can bunch together (hybrid
// fusion scores of 0.0164 down to 0.0156) or trail off to near zero (BM25),
// so only a hit's position between the extremes says which matched best.
func scoreStrength(score, best, worst float64) float64 {
	if best <= worst {
		return 1
	}
	return math.Max(0, math.Min(1, (score-worst)/(best-worst)))
}

func (h *Handler) handleGraphStats(w http.ResponseWriter, r *http.Request) {
	wsID := r.URL.Query().Get("ws")
	if h.data == nil || wsID == "" {
		w.Header().Set("Content-Type", "application/json")
		http.Error(w, `{"error":"missing workspace"}`, http.StatusBadRequest)
		return
	}

	nodeCount, edgeCountByType, err := h.data.GraphStats(r.Context(), wsID)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"node_count":         nodeCount,
		"edge_count_by_type": edgeCountByType,
	})
}

// partialGraphView renders the workspace graph explorer. It loads the
// whole graph as soon as it opens, names every memory, and opens
// Neighbors and Traverse on the most-connected memory by default.
func (h *Handler) partialGraphView(w http.ResponseWriter, r *http.Request) {
	wsID := r.URL.Query().Get("ws")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	if wsID == "" {
		fmt.Fprint(w, `<div class="empty-state"><p>No workspace selected.</p></div>`)
		return
	}

	edgeTypeChecks := ""
	for _, et := range edgeTypes {
		edgeTypeChecks += fmt.Sprintf(`<label class="gx-check"><input type="checkbox" class="edge-type-filter" value="%s" checked> %s</label> `, et, et)
	}

	fmt.Fprintf(w, `<style>
.gx-bar{display:flex;gap:0.75rem;align-items:end;margin-bottom:0.75rem;flex-wrap:wrap}
.gx-bar select{min-width:16rem;max-width:28rem}
.gx-check{display:inline-flex;align-items:center;gap:0.3rem;font-size:0.85rem}
.gx-types{display:flex;gap:0.75rem;flex-wrap:wrap;margin:-0.25rem 0 0.75rem}
.gx-main{display:flex;gap:0.75rem;flex-wrap:wrap}
#graph-container{flex:1 1 32rem;min-width:0;height:620px;border:1px solid var(--border);border-radius:8px;background:var(--bg);position:relative;overflow:hidden}
#graph-detail{flex:0 1 18rem;min-width:14rem;max-height:620px;overflow:auto;border:1px solid var(--border);border-radius:8px;padding:0.75rem;font-size:0.85rem}
#graph-detail h4{margin:0 0 0.25rem;font-size:1rem;word-break:break-word}
#graph-detail ul{list-style:none;padding:0;margin:0.5rem 0}
#graph-detail li{display:flex;gap:0.5rem;align-items:flex-start;padding:0.3rem 0;cursor:pointer;border-bottom:1px solid var(--border)}
#graph-detail li .gx-swatch{margin-top:0.3rem}
#graph-detail li span.gx-link{display:block;word-break:break-word}
#graph-detail li small{display:block;color:var(--text-muted)}
#graph-detail li:hover span.gx-link{text-decoration:underline}
.gx-swatch{display:inline-block;width:0.7rem;height:0.7rem;border-radius:2px;flex:none}
.gx-rank{flex:none;min-width:1.4rem;height:1.4rem;border-radius:999px;background:#22c55e;color:#052e16;font-weight:700;font-size:0.75rem;display:inline-flex;align-items:center;justify-content:center}
.gx-legend{position:absolute;top:0.5rem;left:0.5rem;display:flex;flex-wrap:wrap;gap:0.35rem;max-width:calc(100%% - 9rem);z-index:2}
.gx-legend button{display:inline-flex;align-items:center;gap:0.3rem;font-size:0.75rem;padding:0.15rem 0.45rem;border:1px solid var(--border);border-radius:999px;background:var(--bg-card);color:var(--text);cursor:pointer}
.gx-legend button.off{opacity:0.35;text-decoration:line-through}
.gx-scale{position:absolute;bottom:0.5rem;left:0.5rem;z-index:2;display:flex;align-items:center;gap:0.4rem;font-size:0.75rem;padding:0.2rem 0.5rem;border:1px solid var(--border);border-radius:6px;background:var(--bg-card)}
.gx-scale i{display:inline-block;width:6rem;height:0.6rem;border-radius:3px}
.gx-tools{position:absolute;top:0.5rem;right:0.5rem;display:flex;gap:0.35rem;z-index:2}
.gx-tools button,.gx-tools label{font-size:0.75rem;padding:0.15rem 0.5rem;border:1px solid var(--border);border-radius:6px;background:var(--bg-card);color:var(--text);cursor:pointer;display:inline-flex;align-items:center;gap:0.3rem}
</style>
<div class="card mb-2">
<h3 class="card-title">Context Graph</h3>
<form class="gx-bar" id="graph-query" onsubmit="runQuery();return false" style="padding:0.6rem;border:1px solid var(--border);border-radius:8px">
  <label style="flex:1 1 18rem">Which memories does a query pull in?
    <input type="search" id="gq-text" placeholder="keywords, or e.g. peer AND (key OR secret) NOT &quot;test data&quot;" style="width:100%%" maxlength="500"
      title="AND, OR, NOT (upper case), -word, &quot;exact phrase&quot; and parentheses; adjacent terms must all match. Terms match whole words in a memory&rsquo;s content.">
  </label>
  <label>Mode <select id="gq-mode"><option value="hybrid">hybrid</option><option value="keyword">keyword</option><option value="vector">vector</option></select></label>
  <label title="Plain keywords: rank memories matching any of them, or keep only memories containing all of them. Queries with AND / OR / NOT, quotes or parentheses are always evaluated as boolean expressions.">Match <select id="gq-match"><option value="any">any word (ranked)</option><option value="all">all words</option></select></label>
  <label>Top <input type="number" id="gq-k" value="10" min="1" max="50" style="width:64px"></label>
  <label class="gx-check" title="Show only the matches and the memories directly linked to them"><input type="checkbox" id="gq-expand"> Matches + neighbours only</label>
  <button class="btn btn-primary" type="submit">Find</button>
  <button class="btn btn-secondary" type="button" onclick="clearQuery()">Clear</button>
</form>
<div class="tabs" style="margin-bottom:0.75rem">
  <a class="tab active" data-tab="overview" onclick="showGraphTab('overview',this)">Overview</a>
  <a class="tab" data-tab="neighbors" onclick="showGraphTab('neighbors',this)">Neighbors</a>
  <a class="tab" data-tab="traverse" onclick="showGraphTab('traverse',this)">Traverse</a>
</div>

<div id="graph-tab-overview" class="gx-bar">
  <label>Focus on <select id="graph-seed"><option value="">All memories</option></select></label>
  <label>Depth <input type="number" id="graph-depth" value="2" min="1" max="5" style="width:70px"></label>
  <button class="btn btn-secondary" onclick="loadGraph()">Reload</button>
</div>

<div id="graph-tab-neighbors" style="display:none">
  <div class="gx-bar">
    <label>Memory <select id="nb-memory-id"></select></label>
    <label>Direction <select id="nb-direction"><option value="both">both</option><option value="out">out</option><option value="in">in</option></select></label>
    <label>Max neighbors <input type="number" id="nb-k" value="50" min="1" max="200" style="width:80px"></label>
  </div>
  <div id="nb-edge-types" class="gx-types">%s</div>
</div>

<div id="graph-tab-traverse" style="display:none">
  <div class="gx-bar">
    <label>Start from <select id="tr-seed"></select></label>
    <label>Depth <input type="number" id="tr-depth" value="2" min="1" max="5" style="width:70px"></label>
    <label>Direction <select id="tr-direction"><option value="both">both</option><option value="out">out</option><option value="in">in</option></select></label>
  </div>
  <div id="tr-edge-types" class="gx-types">%s</div>
</div>

<div id="graph-stats" class="text-muted mb-1">Loading graph…</div>
<div class="gx-main">
  <div id="graph-container">
    <div id="graph-legend" class="gx-legend"></div>
    <div id="graph-scale" class="gx-scale" hidden></div>
    <div class="gx-tools">
      <label title="Show every memory name, even where names overlap"><input type="checkbox" id="graph-labels"> All names</label>
      <button type="button" onclick="fitGraph()" title="Fit the graph to the view">Fit</button>
    </div>
    <div id="graph-empty" style="display:flex;align-items:center;justify-content:center;height:100%%">
      <p class="text-muted">Loading graph…</p>
    </div>
    <canvas id="graph-canvas" role="img" aria-label="Context graph: memories and the edges between them" style="display:none"></canvas>
  </div>
  <aside id="graph-detail" aria-live="polite"><p class="text-muted">Click a memory to see its links.</p></aside>
</div>
<p class="text-muted" style="font-size:0.8rem;margin-top:0.5rem">Hover a memory to highlight its links · click to inspect · double-click to open · drag to move · scroll to zoom · click a legend entry to hide that edge type.</p>
<div id="graph-a11y-table" class="sr-only" aria-live="polite"></div>
<div id="graph-tooltip" style="display:none;position:fixed;background:var(--bg-card);color:var(--text);border:1px solid var(--border);border-radius:4px;padding:0.5rem;font-size:0.85rem;box-shadow:var(--shadow);z-index:1000;max-width:320px"></div>
</div>`, edgeTypeChecks, edgeTypeChecks)

	fmt.Fprintf(w, `<script>
var wsID = %q;
`, template.HTMLEscapeString(wsID))

	fmt.Fprint(w, graphViewJS)
}

// graphViewJS is the graph explorer's client: data loading, the memory
// pickers, a force-directed canvas renderer and the detail panel. Memory
// names are user content: they reach the DOM only through textContent or
// escapeHtml, and the canvas only through fillText.
const graphViewJS = `
var EDGE_COLORS = {
  parent_of: '#8b5cf6', derived_from: '#f59e0b', supersedes: '#ef4444', references: '#10b981',
  session_of: '#06b6d4', mentions: '#3b82f6', vector_neighbor: '#94a3b8'
};
var NODE_COLORS = { seed: '#f59e0b', layer_1: '#6366f1', layer_2: '#8b5cf6', layer_3: '#a855f7' };
var graphIndex = null;   // whole-workspace view: names, degree, default seed
var query = null;        // last graph query: {text, mode, hits: {id: hit}, list: [hit]}; hit.strength is 0..1
// Query hits are coloured by strength (where the score sits between the
// query's weakest and best): blue for the weakest through green to lime.
var SCALE_STOPS = [[0x3b, 0x82, 0xf6], [0x22, 0xc5, 0x5e], [0xa3, 0xe6, 0x35]];
var hiddenTypes = {};
var view = null;         // what is on the canvas now
var currentTab = 'overview';

function edgeColor(t) { return EDGE_COLORS[t] || '#64748b'; }
function nodeColor(t) { return NODE_COLORS[t] || '#6366f1'; }
function cssVar(name, fallback) {
  var v = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return v || fallback;
}
function escapeHtml(s) {
  var d = document.createElement('div');
  d.textContent = s == null ? '' : String(s);
  return d.innerHTML;
}
function setStats(text, isError) {
  var el = document.getElementById('graph-stats');
  el.textContent = text;
  el.style.color = isError ? 'var(--danger)' : '';
}
function nameOf(id) {
  if (view && view.byId[id]) return view.byId[id].label;
  if (graphIndex && graphIndex.byId[id]) return graphIndex.byId[id].label;
  return id.slice(0, 8);
}

// fetchGraph runs one graph query and hands its result to done.
function fetchGraph(url, done) {
  setStats('Loading…');
  fetch(url).then(function(r) { return r.json(); }).then(function(d) {
    if (d.error) { setStats('Error: ' + d.error, true); return; }
    done(d);
  }).catch(function() { setStats('Could not load the graph.', true); });
}

// buildIndex remembers the whole workspace graph: every memory's name and
// degree, and the most-connected memory as the default focus.
function buildIndex(d) {
  var byId = {}, degree = {};
  (d.nodes || []).forEach(function(n) { byId[n.id] = n; degree[n.id] = 0; });
  (d.edges || []).forEach(function(e) {
    if (e.source in degree) degree[e.source]++;
    if (e.target in degree) degree[e.target]++;
  });
  var best = null;
  Object.keys(degree).forEach(function(id) { if (best === null || degree[id] > degree[best]) best = id; });
  graphIndex = { byId: byId, degree: degree, defaultSeed: best, nodes: d.nodes || [], edges: d.edges || [] };
  fillPicker('graph-seed', true);
  fillPicker('nb-memory-id', false);
  fillPicker('tr-seed', false);
}

// fillPicker lists the memories by name (with their link count),
// most-connected first is preselected for the required pickers.
function fillPicker(id, withAll) {
  var sel = document.getElementById(id);
  var keep = sel.value;
  sel.innerHTML = '';
  if (withAll) {
    var all = document.createElement('option');
    all.value = ''; all.textContent = 'All memories';
    sel.appendChild(all);
  }
  var ids = Object.keys(graphIndex.byId).sort(function(a, b) {
    return graphIndex.byId[a].label.localeCompare(graphIndex.byId[b].label);
  });
  ids.forEach(function(mid) {
    var o = document.createElement('option');
    o.value = mid;
    o.textContent = graphIndex.byId[mid].label + '  (' + graphIndex.degree[mid] + ' links)';
    sel.appendChild(o);
  });
  if (keep && graphIndex.byId[keep]) sel.value = keep;
  else if (!withAll && graphIndex.defaultSeed) sel.value = graphIndex.defaultSeed;
}

function checkedTypes(containerId) {
  var types = [];
  document.querySelectorAll('#' + containerId + ' .edge-type-filter:checked').forEach(function(c) { types.push(c.value); });
  return types;
}

function showGraphTab(name, el) {
  currentTab = name;
  ['overview', 'neighbors', 'traverse'].forEach(function(t) {
    document.getElementById('graph-tab-' + t).style.display = t === name ? (t === 'overview' ? 'flex' : 'block') : 'none';
  });
  el.parentElement.querySelectorAll('.tab').forEach(function(a) { a.classList.remove('active'); });
  el.classList.add('active');
  runCurrentTab();
}

function runCurrentTab() {
  if (currentTab === 'neighbors') loadNeighbors();
  else if (currentTab === 'traverse') loadTraverse();
  else loadGraph();
}

// focusMemory switches to a tab with the given memory selected.
function focusMemory(id, tab) {
  ['graph-seed', 'nb-memory-id', 'tr-seed'].forEach(function(s) { document.getElementById(s).value = id; });
  showGraphTab(tab, document.querySelector('.tab[data-tab="' + tab + '"]'));
}

function loadGraph() {
  var seed = document.getElementById('graph-seed').value;
  var depth = document.getElementById('graph-depth').value || 2;
  var url = '/ui/api/graph/data?ws=' + encodeURIComponent(wsID) + '&depth=' + depth;
  if (seed) url += '&seed=' + encodeURIComponent(seed);
  fetchGraph(url, function(d) {
    if (!seed) buildIndex(d);
    showResult(d, seed, seed ? 'Around “' + nameOf(seed) + '”' : 'Whole workspace');
  });
}

function loadNeighbors() {
  var memID = document.getElementById('nb-memory-id').value;
  if (!memID) { setStats('This workspace has no memories yet.'); return; }
  var url = '/ui/api/graph/neighbors?ws=' + encodeURIComponent(wsID) + '&memory_id=' + encodeURIComponent(memID) +
    '&direction=' + document.getElementById('nb-direction').value + '&k=' + (document.getElementById('nb-k').value || 50);
  var types = checkedTypes('nb-edge-types');
  if (types.length < EDGE_TYPE_COUNT) url += '&edge_types=' + types.join(',');
  fetchGraph(url, function(d) { showResult(d, memID, 'Neighbors of “' + nameOf(memID) + '”'); });
}

function loadTraverse() {
  var seed = document.getElementById('tr-seed').value;
  if (!seed) { setStats('This workspace has no memories yet.'); return; }
  var url = '/ui/api/graph/traverse?ws=' + encodeURIComponent(wsID) + '&seed=' + encodeURIComponent(seed) +
    '&depth=' + (document.getElementById('tr-depth').value || 2) + '&direction=' + document.getElementById('tr-direction').value;
  var types = checkedTypes('tr-edge-types');
  if (types.length < EDGE_TYPE_COUNT) url += '&edge_types=' + types.join(',');
  fetchGraph(url, function(d) { showResult(d, seed, 'Traverse from “' + nameOf(seed) + '”'); });
}
var EDGE_TYPE_COUNT = Object.keys(EDGE_COLORS).length;

function showResult(d, seedId, title) {
  var nodes = d.nodes || [], edges = d.edges || [];
  var parts = [title + ': ' + nodes.length + ' memories, ' + edges.length + ' links shown'];
  if (d.node_count) parts.push('workspace: ' + d.node_count + ' memories in the graph');
  lastStats = parts.join(' · ');
  setStats(lastStats);
  renderGraph(nodes, edges, seedId);
  if (query) setQueryStats();
}
var lastStats = '';

// ---- graph query ------------------------------------------------------

// runQuery asks the workspace recall which memories the keywords pull in
// and highlights them on the graph (or shows only them and their direct
// links when "Matches + neighbours only" is on).
function runQuery() {
  var text = document.getElementById('gq-text').value.trim();
  if (!text) { clearQuery(); return; }
  var mode = document.getElementById('gq-mode').value;
  var url = '/ui/api/graph/query?ws=' + encodeURIComponent(wsID) + '&q=' + encodeURIComponent(text) +
    '&mode=' + mode + '&match=' + document.getElementById('gq-match').value + '&k=' + (document.getElementById('gq-k').value || 10);
  setStats('Running query…');
  fetch(url).then(function(r) { return r.json(); }).then(function(d) {
    if (d.error) { setStats('Query: ' + d.error, true); return; }
    var hits = {};
    d.hits.forEach(function(h) { hits[h.memory_id] = h; });
    query = { text: text, mode: d.mode, hits: hits, list: d.hits, degraded: d.degraded || [], unevaluated: d.unevaluated || 0 };
    if (document.getElementById('gq-expand').checked) renderExpanded();
    else { draw(); setQueryStats(); }
    if (view) { view.pinned = false; view.selected = null; }
    showDetail(null);
  }).catch(function() { setStats('Query failed.', true); });
}

function clearQuery() {
  var wasExpanded = query && document.getElementById('gq-expand').checked;
  query = null;
  showScale();
  document.getElementById('gq-text').value = '';
  if (wasExpanded) runCurrentTab();
  else { draw(); showDetail(view ? view.selected : null); setStats(lastStats); }
}

// renderExpanded draws the matches plus every memory directly linked to
// them, from the whole-workspace graph: what one hop of graph expansion
// around the recall results would add.
function renderExpanded() {
  if (!graphIndex) return;
  var keep = {};
  Object.keys(query.hits).forEach(function(id) { keep[id] = true; });
  graphIndex.edges.forEach(function(e) {
    if (query.hits[e.source]) keep[e.target] = true;
    if (query.hits[e.target]) keep[e.source] = true;
  });
  var nodes = graphIndex.nodes.filter(function(n) { return keep[n.id]; });
  var edges = graphIndex.edges.filter(function(e) { return keep[e.source] && keep[e.target]; });
  renderGraph(nodes, edges, null);
  setQueryStats();
}

// scoreColor maps a hit's strength (0..1) onto the query colour scale.
function scoreColor(strength) {
  var t = Math.max(0, Math.min(1, strength)) * (SCALE_STOPS.length - 1);
  var i = Math.min(Math.floor(t), SCALE_STOPS.length - 2), f = t - i, a = SCALE_STOPS[i], b = SCALE_STOPS[i + 1];
  return 'rgb(' + a.map(function(c, j) { return Math.round(c + (b[j] - c) * f); }).join(',') + ')';
}

// showScale explains the colours: the weakest and best scores of the query.
function showScale() {
  var el = document.getElementById('graph-scale');
  if (!query || !query.list.length) { el.hidden = true; return; }
  var last = query.list[query.list.length - 1];
  el.innerHTML = '<span>weaker ' + fmtScore(last.score) + '</span><i></i><span>' + fmtScore(query.list[0].score) + ' best</span>';
  el.querySelector('i').style.background = 'linear-gradient(to right,' + [0, 0.5, 1].map(scoreColor).join(',') + ')';
  el.hidden = false;
}

// fmtScore shows three significant digits below 1, so tiny keyword (BM25)
// scores and bunched hybrid ones (0.0164 vs 0.0161) stay distinguishable.
function fmtScore(s) { return Math.abs(s) >= 1 ? s.toFixed(2) : s === 0 ? '0' : s.toPrecision(3); }

function setQueryStats() {
  var inView = query.list.filter(function(h) { return view && view.byId[h.memory_id]; }).length;
  var msg = 'Query “' + query.text + '” (' + query.mode + '): ' + query.list.length + ' memories pulled in, ' +
    inView + ' in this view';
  if (query.degraded.length) msg += ' · degraded: ' + query.degraded.join(', ');
  if (query.unevaluated) msg += ' · ' + query.unevaluated + ' could not be checked against the expression and were left out';
  setStats(msg);
  showScale();
}

// showQueryResults lists the hits best first; clicking one focuses it, or
// opens the graph around it when it is not in the current view.
function showQueryResults(panel) {
  var html = '<h4>Query results</h4><div class="text-muted" style="margin-bottom:0.4rem">“' + escapeHtml(query.text) +
    '” · ' + escapeHtml(query.mode) + '</div>';
  if (!query.list.length) {
    panel.innerHTML = html + '<p class="text-muted">No memories matched. Try other keywords or the vector mode.</p>';
    return;
  }
  html += '<ul>';
  query.list.forEach(function(h) {
    var here = view && view.byId[h.memory_id];
    html += '<li data-hit="' + escapeHtml(h.memory_id) + '"><span class="gx-rank" style="background:' + scoreColor(h.strength) + '">' + h.rank + '</span><div><span class="gx-link">' +
      escapeHtml(nameOf(h.memory_id)) + '</span><small>score ' + fmtScore(h.score) + (here ? '' : ' · not in this view') +
      '</small><small>' + escapeHtml((h.text || '').slice(0, 140)) + '</small></div></li>';
  });
  panel.innerHTML = html + '</ul>';
  panel.querySelectorAll('li[data-hit]').forEach(function(li) {
    li.onclick = function() {
      var id = li.getAttribute('data-hit');
      if (view && view.byId[id]) { view.selected = id; view.pinned = true; showDetail(id); draw(); }
      else focusMemory(id, 'overview');
    };
  });
}

// ---- rendering --------------------------------------------------------

function renderGraph(nodes, edges, seedId) {
  var container = document.getElementById('graph-container');
  var canvas = document.getElementById('graph-canvas');
  var empty = document.getElementById('graph-empty');
  if (!nodes.length) {
    view = null;
    canvas.style.display = 'none';
    empty.style.display = 'flex';
    empty.innerHTML = '<p class="text-muted">No memories to show here. Add memories, or link them from a memory&rsquo;s Edges tab.</p>';
    document.getElementById('graph-legend').innerHTML = '';
    showDetail(null);
    return;
  }
  empty.style.display = 'none';
  canvas.style.display = 'block';

  var byId = {}, idx = {}, adj = {}, degree = {};
  nodes.forEach(function(n, i) { byId[n.id] = n; idx[n.id] = i; adj[n.id] = {}; degree[n.id] = 0; });
  edges = edges.filter(function(e) { return e.source in idx && e.target in idx && e.source !== e.target; });
  edges.forEach(function(e) {
    adj[e.source][e.target] = true; adj[e.target][e.source] = true;
    degree[e.source]++; degree[e.target]++;
  });

  view = {
    nodes: nodes, edges: edges, byId: byId, idx: idx, adj: adj, degree: degree, seed: seedId || null,
    pos: layout(nodes, edges, idx, seedId), zoom: 1, panX: 0, panY: 0,
    // The focus memory starts selected (its links fill the panel) but does
    // not dim the rest until the user hovers or clicks.
    hover: null, selected: seedId && seedId in idx ? seedId : null, pinned: false, drag: null
  };
  sizeCanvas();
  fitGraph();
  renderLegend();
  renderA11y();
  showDetail(view.selected);
  bindCanvas(canvas);
}

function radius(id) { return 7 + Math.min(14, 2.2 * Math.sqrt(view.degree[id] || 0)); }

function sizeCanvas() {
  var container = document.getElementById('graph-container');
  var canvas = document.getElementById('graph-canvas');
  var dpr = window.devicePixelRatio || 1;
  view.w = container.clientWidth; view.h = container.clientHeight;
  canvas.style.width = view.w + 'px'; canvas.style.height = view.h + 'px';
  canvas.width = Math.round(view.w * dpr); canvas.height = Math.round(view.h * dpr);
  view.dpr = dpr;
}

// layout is a Fruchterman-Reingold force layout, O(iterations * n^2): fine
// for the console's 200-memory cap. The focus memory is pinned at the centre.
function layout(nodes, edges, idx, seedId) {
  var n = nodes.length, area = 1000 * 700, k = Math.sqrt(area / Math.max(n, 1)) * 0.9;
  var pos = nodes.map(function(_, i) {
    var a = 2 * Math.PI * i / n, r = 220 + 40 * (i % 3);
    return { x: r * Math.cos(a), y: r * Math.sin(a) };
  });
  var pinned = seedId && seedId in idx ? idx[seedId] : -1;
  if (pinned >= 0) pos[pinned] = { x: 0, y: 0 };
  var temp = 120;
  for (var it = 0; it < 300; it++) {
    var dx = new Array(n).fill(0), dy = new Array(n).fill(0);
    for (var i = 0; i < n; i++) {
      for (var j = i + 1; j < n; j++) {
        var vx = pos[i].x - pos[j].x, vy = pos[i].y - pos[j].y;
        var d2 = Math.max(vx * vx + vy * vy, 0.01), f = k * k / d2;
        dx[i] += vx * f; dy[i] += vy * f; dx[j] -= vx * f; dy[j] -= vy * f;
      }
    }
    edges.forEach(function(e) {
      var a = idx[e.source], b = idx[e.target];
      var vx = pos[a].x - pos[b].x, vy = pos[a].y - pos[b].y;
      var d = Math.max(Math.sqrt(vx * vx + vy * vy), 0.01), f = d / k;
      dx[a] -= vx * f; dy[a] -= vy * f; dx[b] += vx * f; dy[b] += vy * f;
    });
    for (var m = 0; m < n; m++) {
      if (m === pinned) continue;
      var len = Math.max(Math.sqrt(dx[m] * dx[m] + dy[m] * dy[m]), 0.01);
      pos[m].x += dx[m] / len * Math.min(len, temp);
      pos[m].y += dy[m] / len * Math.min(len, temp);
    }
    temp *= 0.985;
  }
  return pos;
}

function fitGraph() {
  if (!view) return;
  var minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
  view.pos.forEach(function(p) {
    minX = Math.min(minX, p.x); maxX = Math.max(maxX, p.x);
    minY = Math.min(minY, p.y); maxY = Math.max(maxY, p.y);
  });
  var padX = 110, padTop = 56, padBottom = 40;
  var bw = Math.max(maxX - minX, 1), bh = Math.max(maxY - minY, 1);
  view.zoom = Math.min((view.w - 2 * padX) / bw, (view.h - padTop - padBottom) / bh, 1.6);
  view.panX = view.w / 2 - (minX + bw / 2) * view.zoom;
  view.panY = padTop + (view.h - padTop - padBottom) / 2 - (minY + bh / 2) * view.zoom;
  draw();
}

function toScreen(p) { return { x: p.x * view.zoom + view.panX, y: p.y * view.zoom + view.panY }; }

// focusSet is the hovered (else clicked) memory and its direct links.
function focusId() { return view.hover || (view.pinned ? view.selected : null); }
function focusSet() {
  var f = focusId();
  if (!f) return null;
  var s = {}; s[f] = true;
  Object.keys(view.adj[f]).forEach(function(id) { s[id] = true; });
  return s;
}

function draw() {
  if (!view) return;
  var canvas = document.getElementById('graph-canvas'), ctx = canvas.getContext('2d');
  ctx.setTransform(view.dpr, 0, 0, view.dpr, 0, 0);
  ctx.clearRect(0, 0, view.w, view.h);
  var focus = focusSet(), hits = query ? query.hits : null, sans = cssVar('--sans', 'system-ui, sans-serif');
  var textColor = cssVar('--text', '#e2e8f0'), pill = cssVar('--bg-card', '#1e293b');

  view.edges.forEach(function(e) {
    if (hiddenTypes[e.label]) return;
    var a = toScreen(view.pos[view.idx[e.source]]), b = toScreen(view.pos[view.idx[e.target]]);
    // Hover/click focus wins; otherwise a query lights links between hits
    // (and, faintly, links from a hit to a neighbour).
    var f = focusId(), alpha;
    if (focus) alpha = e.source === f || e.target === f ? 0.95 : 0.08;
    else if (hits) alpha = hits[e.source] && hits[e.target] ? 0.95 : hits[e.source] || hits[e.target] ? 0.3 : 0.06;
    else alpha = 0.55;
    ctx.globalAlpha = alpha;
    ctx.strokeStyle = edgeColor(e.label);
    ctx.lineWidth = e.label === 'vector_neighbor' ? 1 : 1.8;
    ctx.setLineDash(e.label === 'vector_neighbor' ? [4, 4] : []);
    var ang = Math.atan2(b.y - a.y, b.x - a.x), rb = radius(e.target) * Math.min(view.zoom, 1.4) + 2;
    var ex = b.x - rb * Math.cos(ang), ey = b.y - rb * Math.sin(ang);
    ctx.beginPath(); ctx.moveTo(a.x, a.y); ctx.lineTo(ex, ey); ctx.stroke();
    ctx.setLineDash([]);
    if (e.label !== 'vector_neighbor') {
      ctx.fillStyle = edgeColor(e.label);
      ctx.beginPath();
      ctx.moveTo(ex, ey);
      ctx.lineTo(ex - 9 * Math.cos(ang - 0.35), ey - 9 * Math.sin(ang - 0.35));
      ctx.lineTo(ex - 9 * Math.cos(ang + 0.35), ey - 9 * Math.sin(ang + 0.35));
      ctx.closePath(); ctx.fill();
    }
  });
  ctx.globalAlpha = 1;

  var forceAll = document.getElementById('graph-labels').checked;
  var labels = [];
  view.nodes.forEach(function(n, i) {
    var p = toScreen(view.pos[i]), r = radius(n.id) * Math.min(view.zoom, 1.4);
    var hit = hits && hits[n.id];
    var dim = focus ? !focus[n.id] : hits ? !hit : false;
    ctx.globalAlpha = dim ? 0.2 : 1;
    ctx.beginPath(); ctx.arc(p.x, p.y, r, 0, 2 * Math.PI);
    ctx.fillStyle = hit ? scoreColor(hit.strength) : nodeColor(n.type); ctx.fill();
    var mark = n.id === view.selected || n.id === view.hover;
    ctx.lineWidth = mark || hit ? 3 : 1.5;
    ctx.strokeStyle = mark ? '#f59e0b' : hit ? '#ffffff' : 'rgba(255,255,255,0.85)';
    ctx.stroke();
    if (hit) {
      // Rank badge: where this memory placed in the query's results.
      var bx = p.x + r * 0.75, by = p.y - r * 0.75;
      ctx.beginPath(); ctx.arc(bx, by, 8, 0, 2 * Math.PI);
      ctx.fillStyle = scoreColor(hit.strength); ctx.fill();
      ctx.fillStyle = '#052e16'; ctx.font = 'bold 10px ' + sans;
      ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
      ctx.fillText(String(hit.rank), bx, by + 0.5);
    }
    if (!dim) labels.push({ n: n, p: p, r: r, hit: hit });
  });
  ctx.globalAlpha = 1;

  // Labels: the focused memories first, then the best connected; a label
  // that would overlap one already placed is skipped unless "All names" is
  // on, so names never pile on top of each other. O(labels^2).
  var fid = focusId() || view.selected;
  function prio(l) { return l.n.id === fid ? 3 : focus && focus[l.n.id] ? 2 : l.hit ? 1 : 0; }
  labels.sort(function(a, b) {
    return prio(b) - prio(a) || (a.hit && b.hit ? a.hit.rank - b.hit.rank : 0) || view.degree[b.n.id] - view.degree[a.n.id];
  });
  ctx.font = '12px ' + sans;
  ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
  var placed = [];
  labels.forEach(function(l) {
    var text = l.n.label, tw = ctx.measureText(text).width, y = l.p.y + l.r + 11;
    var box = { x0: l.p.x - tw / 2 - 5, x1: l.p.x + tw / 2 + 5, y0: y - 9, y1: y + 9 };
    var clash = placed.some(function(b) { return box.x0 < b.x1 && b.x0 < box.x1 && box.y0 < b.y1 && b.y0 < box.y1; });
    if (clash && !forceAll && l.n.id !== fid) return;
    placed.push(box);
    ctx.globalAlpha = 0.88; ctx.fillStyle = pill;
    roundRect(ctx, l.p.x - tw / 2 - 5, y - 9, tw + 10, 18, 5); ctx.fill();
    ctx.globalAlpha = 1; ctx.fillStyle = textColor;
    ctx.fillText(text, l.p.x, y);
  });
}

function roundRect(ctx, x, y, w, h, r) {
  ctx.beginPath();
  ctx.moveTo(x + r, y); ctx.arcTo(x + w, y, x + w, y + h, r); ctx.arcTo(x + w, y + h, x, y + h, r);
  ctx.arcTo(x, y + h, x, y, r); ctx.arcTo(x, y, x + w, y, r); ctx.closePath();
}

function nodeAt(sx, sy) {
  for (var i = view.nodes.length - 1; i >= 0; i--) {
    var p = toScreen(view.pos[i]), r = radius(view.nodes[i].id) * Math.min(view.zoom, 1.4) + 3;
    if ((p.x - sx) * (p.x - sx) + (p.y - sy) * (p.y - sy) <= r * r) return view.nodes[i].id;
  }
  return null;
}

function edgeAt(sx, sy) {
  for (var i = 0; i < view.edges.length; i++) {
    var e = view.edges[i];
    if (hiddenTypes[e.label]) continue;
    var a = toScreen(view.pos[view.idx[e.source]]), b = toScreen(view.pos[view.idx[e.target]]);
    var vx = b.x - a.x, vy = b.y - a.y, l2 = vx * vx + vy * vy;
    if (l2 < 1) continue;
    var t = Math.max(0, Math.min(1, ((sx - a.x) * vx + (sy - a.y) * vy) / l2));
    var px = a.x + t * vx - sx, py = a.y + t * vy - sy;
    if (px * px + py * py < 25) return e;
  }
  return null;
}

function bindCanvas(canvas) {
  var tooltip = document.getElementById('graph-tooltip');
  function local(ev) { var r = canvas.getBoundingClientRect(); return { x: ev.clientX - r.left, y: ev.clientY - r.top }; }
  function tip(html, ev) {
    if (!html) { tooltip.style.display = 'none'; return; }
    tooltip.innerHTML = html; tooltip.style.display = 'block';
    tooltip.style.left = (ev.clientX + 14) + 'px'; tooltip.style.top = (ev.clientY + 14) + 'px';
  }
  canvas.onmousedown = function(ev) {
    var p = local(ev), hit = nodeAt(p.x, p.y);
    view.drag = { node: hit, x: p.x, y: p.y, panX: view.panX, panY: view.panY, moved: false };
  };
  canvas.onmousemove = function(ev) {
    var p = local(ev), d = view.drag;
    if (d) {
      if (Math.abs(p.x - d.x) + Math.abs(p.y - d.y) > 3) d.moved = true;
      if (d.node) {
        var q = view.pos[view.idx[d.node]];
        q.x = (p.x - view.panX) / view.zoom; q.y = (p.y - view.panY) / view.zoom;
      } else {
        view.panX = d.panX + p.x - d.x; view.panY = d.panY + p.y - d.y;
      }
      tip(null); draw(); return;
    }
    var hit = nodeAt(p.x, p.y);
    if (hit !== view.hover) { view.hover = hit; draw(); }
    canvas.style.cursor = hit ? 'pointer' : 'grab';
    if (hit) {
      tip('<strong>' + escapeHtml(view.byId[hit].label) + '</strong><br><span class="text-muted">' +
        view.degree[hit] + ' links here · click to inspect</span>', ev);
      return;
    }
    var e = edgeAt(p.x, p.y);
    tip(e ? '<strong>' + escapeHtml(e.label) + '</strong><br>' + escapeHtml(nameOf(e.source)) + ' → ' + escapeHtml(nameOf(e.target)) : null, ev);
  };
  canvas.onmouseup = function() {
    var d = view.drag; view.drag = null;
    if (d && !d.moved) { view.selected = d.node; view.pinned = !!d.node; showDetail(d.node); draw(); }
  };
  canvas.onmouseleave = function() { view.drag = null; view.hover = null; tip(null); draw(); };
  canvas.ondblclick = function(ev) {
    var p = local(ev), hit = nodeAt(p.x, p.y);
    if (hit) window.location.href = memoryURL(hit);
  };
  canvas.onwheel = function(ev) {
    ev.preventDefault();
    var p = local(ev), f = ev.deltaY > 0 ? 0.9 : 1.1;
    view.panX = p.x - (p.x - view.panX) * f; view.panY = p.y - (p.y - view.panY) * f;
    view.zoom *= f; draw();
  };
}

function memoryURL(id) { return '/ui/workspaces/' + encodeURIComponent(wsID) + '/memories/' + encodeURIComponent(id); }

function renderLegend() {
  var counts = {};
  view.edges.forEach(function(e) { counts[e.label] = (counts[e.label] || 0) + 1; });
  var box = document.getElementById('graph-legend');
  box.innerHTML = '';
  Object.keys(counts).sort().forEach(function(t) {
    var b = document.createElement('button');
    b.type = 'button';
    b.className = hiddenTypes[t] ? 'off' : '';
    b.title = 'Show or hide ' + t + ' links';
    var sw = document.createElement('span');
    sw.className = 'gx-swatch'; sw.style.background = edgeColor(t);
    b.appendChild(sw);
    b.appendChild(document.createTextNode(t + ' ' + counts[t]));
    b.onclick = function() { hiddenTypes[t] = !hiddenTypes[t]; b.className = hiddenTypes[t] ? 'off' : ''; draw(); };
    box.appendChild(b);
  });
}

// showDetail fills the side panel for one memory: its name, id and every
// link in the current view, each clickable.
function showDetail(id) {
  var panel = document.getElementById('graph-detail');
  if (!id || !view || !view.byId[id]) {
    if (query) showQueryResults(panel);
    else panel.innerHTML = '<p class="text-muted">Click a memory to see its links.</p>';
    return;
  }
  var links = view.edges.filter(function(e) { return e.source === id || e.target === id; });
  var html = (query ? '<a href="#" data-back="1" style="font-size:0.8rem">← Query results</a>' : '') +
    '<h4>' + escapeHtml(view.byId[id].label) + '</h4>' +
    (query && query.hits[id] ? '<div style="color:' + scoreColor(query.hits[id].strength) + ';font-size:0.8rem">Query hit #' + query.hits[id].rank +
      ' · score ' + fmtScore(query.hits[id].score) + '</div>' : '') +
    '<div class="text-muted" style="font-family:var(--mono);font-size:0.75rem;word-break:break-all">' + escapeHtml(id) + '</div>' +
    '<div style="display:flex;gap:0.35rem;flex-wrap:wrap;margin:0.6rem 0">' +
    '<a class="btn btn-sm btn-primary" href="' + memoryURL(id) + '">Open</a>' +
    '<button class="btn btn-sm btn-secondary" type="button" data-go="neighbors">Neighbors</button>' +
    '<button class="btn btn-sm btn-secondary" type="button" data-go="traverse">Traverse from here</button></div>' +
    '<strong>' + links.length + ' link' + (links.length === 1 ? '' : 's') + ' in this view</strong><ul>';
  links.forEach(function(e) {
    var out = e.source === id, other = out ? e.target : e.source;
    html += '<li data-id="' + escapeHtml(other) + '"><span class="gx-swatch" style="background:' + edgeColor(e.label) + '"></span>' +
      '<div><span class="gx-link">' + escapeHtml(nameOf(other)) + '</span><small>' + (out ? '→ ' : '← ') + escapeHtml(e.label) + '</small></div></li>';
  });
  panel.innerHTML = html + '</ul>';
  panel.querySelectorAll('li[data-id]').forEach(function(li) {
    li.onclick = function() { view.selected = li.getAttribute('data-id'); view.pinned = true; showDetail(view.selected); draw(); };
  });
  panel.querySelectorAll('button[data-go]').forEach(function(b) {
    b.onclick = function() { focusMemory(id, b.getAttribute('data-go')); };
  });
  var back = panel.querySelector('a[data-back]');
  if (back) back.onclick = function(ev) { ev.preventDefault(); view.selected = null; view.pinned = false; showDetail(null); draw(); };
}

function renderA11y() {
  var html = '<table><caption>Memories in the graph</caption><thead><tr><th>Memory</th><th>Links</th></tr></thead><tbody>';
  view.nodes.forEach(function(n) { html += '<tr><td>' + escapeHtml(n.label) + '</td><td>' + view.degree[n.id] + '</td></tr>'; });
  html += '</tbody></table><table><caption>Links</caption><thead><tr><th>From</th><th>Type</th><th>To</th></tr></thead><tbody>';
  view.edges.forEach(function(e) {
    html += '<tr><td>' + escapeHtml(nameOf(e.source)) + '</td><td>' + escapeHtml(e.label) + '</td><td>' + escapeHtml(nameOf(e.target)) + '</td></tr>';
  });
  document.getElementById('graph-a11y-table').innerHTML = html + '</tbody></table>';
}

// Controls re-run the current view as soon as they change.
['graph-tab-overview', 'graph-tab-neighbors', 'graph-tab-traverse'].forEach(function(t) {
  document.getElementById(t).addEventListener('change', runCurrentTab);
});
document.getElementById('graph-labels').addEventListener('change', draw);
['gq-mode', 'gq-match', 'gq-k'].forEach(function(id) {
  document.getElementById(id).addEventListener('change', function() { if (query) runQuery(); });
});
document.getElementById('gq-expand').addEventListener('change', function() {
  if (!query) return;
  if (this.checked) renderExpanded(); else runCurrentTab();
});
window.onresize = function() { if (view) { sizeCanvas(); draw(); } };
new MutationObserver(draw).observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });

// Open with the whole workspace graph; it also fills the memory pickers.
requestAnimationFrame(loadGraph);
</script>`
