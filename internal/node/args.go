package node

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
)

// argAliases bridges filter names that read the same. An Agent carrying
// name_contains from get_ui_tree into list_dir gets the alias honoured *and* a
// warning naming the canonical argument, so the mix-up costs one round instead
// of teaching it that filtering does not work.
var argAliases = map[string]map[string]string{
	"list_dir":         {"name_contains": "pattern"},
	"get_ui_tree":      {"pattern": "name_contains"},
	"find_elements":    {"pattern": "name_contains"},
	"wait_for_element": {"pattern": "name_contains"},
}

// The two names cannot simply be unified because they do not mean the same
// thing. list_dir's pattern takes a glob *or* a plain substring; UIA's
// name_contains is substring only. Carrying "*.log" into name_contains means
// searching for an asterisk in a control name, which returns nothing — and
// "nothing" reads to an agent as "this element does not exist", which is worse
// than an error. So the bridge only carries values that survive the trip.
func aliasFits(canon string, value any) bool {
	text, isText := value.(string)
	if !isText || text == "" {
		return false
	}
	return canon == "pattern" || !strings.ContainsAny(text, "*?[")
}

// aliasWhyNot says what has to change. aliasFits only ever refuses for the
// UIA side (list_dir's pattern takes any string), so the string case is always
// "you handed me a glob"; anything else means the value is not a filter at all.
func aliasWhyNot(canon string, value any) string {
	if _, isText := value.(string); !isText {
		return fmt.Sprintf("%s 要的是字符串，这次传的是 %v", canon, briefValue(value))
	}
	return fmt.Sprintf("name_contains 只在控件 Name 里找子串，不认 glob（当前 %q）", briefArg(value.(string)))
}

func briefValue(value any) string {
	// JSON keeps a nested map or array readable. What json cannot encode
	// (channel, func, NaN) has no useful rendering either — Go prints a bare
	// address — so name the type instead. Both paths go through briefArg so a
	// huge value cannot stretch the warning.
	if buf, err := json.Marshal(value); err == nil {
		return briefArg(string(buf))
	}
	return briefArg(fmt.Sprintf("%T", value))
}

// argGuard rewrites aliased arguments and returns the warnings for everything
// this tool never declared.
//
// Refusing outright would break clients that legitimately attach extra fields,
// but dropping them in silence leaves the Agent believing it got the filtered
// result it asked for. So the call runs with the arguments that do mean
// something, and the answer says what was not used.
func (n *Node) argGuard(tool string, req mcp.CallToolRequest) []string {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok || len(args) == 0 {
		return nil
	}
	declared := n.declaredArgs(tool)
	if len(declared) == 0 {
		return nil
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var warns []string
	for _, key := range keys {
		if declared[key] {
			continue
		}
		// An alias that points at something the schema does not have falls
		// through to the "not recognised" note below.
		if canon := argAliases[tool][key]; canon != "" && declared[canon] {
			if !aliasFits(canon, args[key]) {
				warns = append(warns, fmt.Sprintf(
					"参数 %q 在本工具里叫 %q，但这次没有代用它的值：%s。"+
						"把 %q 写成子串（去掉 * ? [ 这些通配符）再调一次",
					briefArg(key), canon, aliasWhyNot(canon, args[key]), canon))
				continue
			}
			if _, taken := args[canon]; !taken {
				args[canon] = args[key]
			}
			delete(args, key)
			warns = append(warns, fmt.Sprintf(
				"参数 %q 不是本工具的名字，这次已按 %q 处理；下次直接写 %q", briefArg(key), canon, canon))
			continue
		}
		warns = append(warns, fmt.Sprintf("参数 %q 本工具不认识，这次调用没有用到它%s",
			briefArg(key), suggestArg(key, declared)))
	}
	return warns
}

// maxArgNameLen bounds how much of a hallucinated argument name goes into a
// warning. A client that sends a 5KB key would otherwise get a 5KB note back on
// every call, and the audit line with it.
const maxArgNameLen = 48

// briefArg trims by runes so a Chinese or emoji name is cut at a character
// boundary rather than mid-glyph, and says how long the real name was — an
// agent that sees "共 812 字" knows it invented the whole thing rather than
// mistyping one letter.
func briefArg(key string) string {
	r := []rune(key)
	if len(r) <= maxArgNameLen {
		return key
	}
	return fmt.Sprintf("%s…（共 %d 字，已截断）", string(r[:maxArgNameLen]), len(r))
}

// suggestArg guesses what the caller meant. Only near misses get named; a
// unrelated argument just gets the real list handed back.
func suggestArg(key string, declared map[string]bool) string {
	names := make([]string, 0, len(declared))
	for name := range declared {
		names = append(names, name)
	}
	sort.Strings(names)

	// Distances over a runaway key cost more than they tell you, and nothing
	// this long is a typo of something in the schema.
	if n := len([]rune(key)); n > 3*maxArgNameLen {
		return "；本工具可用的参数是 " + strings.Join(names, ", ")
	}

	best, bestCost := "", editDistance(key, "max_nodes")+1
	for _, name := range names {
		if cost := editDistance(strings.ToLower(key), strings.ToLower(name)); cost < bestCost {
			best, bestCost = name, cost
		}
	}
	limit := 3
	if len([]rune(key)) < 6 {
		limit = 2
	}
	if best != "" && bestCost <= limit {
		return fmt.Sprintf("；是不是想写 %q", best)
	}
	return "；本工具可用的参数是 " + strings.Join(names, ", ")
}

// cloneArgs keeps what the caller actually sent. The guard rewrites the live
// argument map, and the audit log should show the mistake rather than the fix.
func cloneArgs(args map[string]any) map[string]any {
	if len(args) == 0 {
		return nil
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
	}
	return out
}

// declaredArgs caches each tool's argument names off the registered schemas so
// a call does not rebuild the set every time.
func (n *Node) declaredArgs(tool string) map[string]bool {
	n.argMu.Lock()
	defer n.argMu.Unlock()
	if cached, ok := n.argNames[tool]; ok {
		return cached
	}
	out := map[string]bool{}
	if st := n.mcp.GetTool(tool); st != nil {
		for name := range st.Tool.InputSchema.Properties {
			out[name] = true
		}
	}
	if n.argNames == nil {
		n.argNames = map[string]map[string]bool{}
	}
	n.argNames[tool] = out
	return out
}

// withWarnings merges notes into a result's warnings field, keeping whatever
// the handler already had to say.
func withWarnings(res result, warns []string) result {
	if len(warns) == 0 {
		return res
	}
	for i, block := range res.content {
		// Screenshot-style results put the JSON in a text block next to the
		// image; bytes there counts the image, so leave it alone.
		if text, ok := block.(mcp.TextContent); ok {
			res.content[i] = mcp.NewTextContent(mergeWarnings(text.Text, warns))
			return res
		}
	}
	res.text = mergeWarnings(res.text, warns)
	res.bytes = len(res.text)
	return res
}

func mergeWarnings(text string, warns []string) string {
	var body map[string]any
	if err := json.Unmarshal([]byte(text), &body); err != nil || body == nil {
		// Not a JSON payload (a plain-text answer, say) — say it out loud
		// rather than losing the note.
		if text == "" {
			return strings.Join(warns, "\n")
		}
		return text + "\n警告: " + strings.Join(warns, "；")
	}
	merged := warns
	if existing, ok := body["warnings"].([]any); ok {
		for _, w := range existing {
			if s, ok := w.(string); ok {
				merged = append([]string{s}, merged...)
			}
		}
	}
	body["warnings"] = merged
	buf, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return text
	}
	return string(buf)
}

// editDistance counts runes, not bytes: argument names arrive in Chinese and
// emoji as often as in ASCII, and a byte distance would call 名称 and 名字 three
// edits apart when they are one.
func editDistance(a, b string) int {
	if a == b {
		return 0
	}
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	cur := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min(cur[j-1]+1, min(prev[j]+1, prev[j-1]+cost))
		}
		prev, cur = cur, prev
	}
	return prev[len(br)]
}
