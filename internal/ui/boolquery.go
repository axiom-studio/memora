package ui

import (
	"fmt"
	"strings"
	"unicode"
)

// boolQuery is a parsed boolean graph query: AND, OR and NOT (upper case),
// "-term", "quoted phrases" and parentheses, with an implicit AND between
// adjacent terms. Recall cannot evaluate it — the keyword stores reduce
// every query to an OR of quoted terms on purpose, so query text never
// becomes FTS5 or tsquery syntax — so the graph query recalls on the
// positive terms and keeps the memories whose content satisfies the
// expression.
type boolQuery struct {
	root boolNode
}

// boolNode is one node of the expression tree. A leaf holds the words of
// a term or phrase; an inner node combines its children with op.
type boolNode struct {
	op       string // "word", "and", "or", "not"
	words    []string
	children []boolNode
}

// parseBoolQuery parses q. It returns nil for a plain query — no
// operators, quotes, parentheses or "-term", and allWords off — so plain
// queries keep the ranked any-word recall. allWords turns a plain query
// into an AND of its words.
func parseBoolQuery(q string, allWords bool) (*boolQuery, error) {
	toks, boolean := tokenizeBoolQuery(q)
	if !boolean && !allWords {
		return nil, nil
	}
	p := &boolParser{toks: toks}
	root, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos < len(p.toks) {
		return nil, fmt.Errorf("unexpected %q", p.toks[p.pos].text)
	}
	bq := &boolQuery{root: root}
	if len(bq.searchTerms()) == 0 {
		return nil, fmt.Errorf("the query needs at least one term that is not negated")
	}
	return bq, nil
}

type boolToken struct {
	kind string // "word", "phrase", "op", "(", ")", "-"
	text string
}

// tokenizeBoolQuery splits q into tokens and reports whether it uses any
// boolean syntax. O(len(q)).
func tokenizeBoolQuery(q string) ([]boolToken, bool) {
	var toks []boolToken
	boolean := false
	rs := []rune(q)
	for i := 0; i < len(rs); {
		r := rs[i]
		switch {
		case unicode.IsSpace(r):
			i++
		case r == '(' || r == ')':
			toks = append(toks, boolToken{kind: string(r), text: string(r)})
			boolean = true
			i++
		case r == '-' && (i == 0 || unicode.IsSpace(rs[i-1]) || rs[i-1] == '(') && i+1 < len(rs) && !unicode.IsSpace(rs[i+1]):
			toks = append(toks, boolToken{kind: "-", text: "-"})
			boolean = true
			i++
		case r == '"':
			end := i + 1
			for end < len(rs) && rs[end] != '"' {
				end++
			}
			// An unclosed quote runs to the end of the query.
			toks = append(toks, boolToken{kind: "phrase", text: string(rs[i+1 : end])})
			boolean = true
			i = end + 1
		default:
			end := i
			for end < len(rs) && !unicode.IsSpace(rs[end]) && rs[end] != '(' && rs[end] != ')' && rs[end] != '"' {
				end++
			}
			text := string(rs[i:end])
			switch {
			case text == "AND" || text == "OR" || text == "NOT":
				toks = append(toks, boolToken{kind: "op", text: text})
				boolean = true
			case len(matchWords(text)) > 0: // punctuation alone matches nothing; drop it
				toks = append(toks, boolToken{kind: "word", text: text})
			}
			i = end
		}
	}
	return toks, boolean
}

type boolParser struct {
	toks []boolToken
	pos  int
}

func (p *boolParser) peek() *boolToken {
	if p.pos < len(p.toks) {
		return &p.toks[p.pos]
	}
	return nil
}

// parseOr: and ("OR" and)*
func (p *boolParser) parseOr() (boolNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return boolNode{}, err
	}
	node := boolNode{op: "or", children: []boolNode{left}}
	for t := p.peek(); t != nil && t.kind == "op" && t.text == "OR"; t = p.peek() {
		p.pos++
		right, err := p.parseAnd()
		if err != nil {
			return boolNode{}, err
		}
		node.children = append(node.children, right)
	}
	if len(node.children) == 1 {
		return left, nil
	}
	return node, nil
}

// parseAnd: not (["AND"] not)* — adjacent terms are an implicit AND.
func (p *boolParser) parseAnd() (boolNode, error) {
	left, err := p.parseNot()
	if err != nil {
		return boolNode{}, err
	}
	node := boolNode{op: "and", children: []boolNode{left}}
	for t := p.peek(); t != nil && t.kind != ")" && !(t.kind == "op" && t.text == "OR"); t = p.peek() {
		if t.kind == "op" && t.text == "AND" {
			p.pos++
		}
		right, err := p.parseNot()
		if err != nil {
			return boolNode{}, err
		}
		node.children = append(node.children, right)
	}
	if len(node.children) == 1 {
		return left, nil
	}
	return node, nil
}

// parseNot: ("NOT" | "-") not | primary
func (p *boolParser) parseNot() (boolNode, error) {
	if t := p.peek(); t != nil && (t.kind == "-" || (t.kind == "op" && t.text == "NOT")) {
		p.pos++
		child, err := p.parseNot()
		if err != nil {
			return boolNode{}, err
		}
		return boolNode{op: "not", children: []boolNode{child}}, nil
	}
	return p.parsePrimary()
}

// parsePrimary: "(" or ")" | phrase | word
func (p *boolParser) parsePrimary() (boolNode, error) {
	t := p.peek()
	if t == nil {
		return boolNode{}, fmt.Errorf("the query ends where a term was expected")
	}
	p.pos++
	switch t.kind {
	case "(":
		node, err := p.parseOr()
		if err != nil {
			return boolNode{}, err
		}
		if c := p.peek(); c == nil || c.kind != ")" {
			return boolNode{}, fmt.Errorf("missing closing parenthesis")
		}
		p.pos++
		return node, nil
	case "word", "phrase":
		words := matchWords(t.text)
		if len(words) == 0 {
			return boolNode{}, fmt.Errorf("%q has no letters or digits to match", t.text)
		}
		return boolNode{op: "word", words: words}, nil
	default:
		return boolNode{}, fmt.Errorf("unexpected %q where a term was expected", t.text)
	}
}

// searchTerms are the distinct words of the terms that are not negated:
// what recall searches for. A negated term can only remove memories.
func (q *boolQuery) searchTerms() []string {
	var out []string
	seen := map[string]bool{}
	var walk func(n boolNode, negated bool)
	walk = func(n boolNode, negated bool) {
		switch n.op {
		case "word":
			if negated {
				return
			}
			for _, w := range n.words {
				if !seen[w] {
					seen[w] = true
					out = append(out, w)
				}
			}
		case "not":
			walk(n.children[0], !negated)
		default:
			for _, c := range n.children {
				walk(c, negated)
			}
		}
	}
	walk(q.root, false)
	return out
}

// matches reports whether text satisfies the expression. Terms match
// whole words, case-insensitively; a phrase matches its words in a row.
// O(len(text) + terms·words(text)·phrase length).
func (q *boolQuery) matches(text string) bool {
	return q.root.eval(matchWords(text))
}

func (n boolNode) eval(words []string) bool {
	switch n.op {
	case "word":
		return containsRun(words, n.words)
	case "not":
		return !n.children[0].eval(words)
	case "and":
		for _, c := range n.children {
			if !c.eval(words) {
				return false
			}
		}
		return true
	default: // "or"
		for _, c := range n.children {
			if c.eval(words) {
				return true
			}
		}
		return false
	}
}

// matchWords lower-cases s and splits it into runs of letters and digits,
// the same word boundaries the keyword search uses.
func matchWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// containsRun reports whether run appears in words as consecutive words.
func containsRun(words, run []string) bool {
	for i := 0; i+len(run) <= len(words); i++ {
		j := 0
		for j < len(run) && words[i+j] == run[j] {
			j++
		}
		if j == len(run) {
			return true
		}
	}
	return false
}
