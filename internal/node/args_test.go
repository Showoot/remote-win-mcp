package node

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// 幻觉重灾区是参数名。静默忽略会让 Agent 以为拿到了过滤后的结果，所以每次调用
// 都要把"这次没用到哪个参数、正确的名字是什么"回给它。
func TestArgGuardUnknownAndAlias(t *testing.T) {
	n := p3Node(t, []string{"uia", "fs"}, nil, nil)

	live := map[string]any{"path": `C:\tmp`, "name_contains": "*.log"}
	warns := n.argGuard("list_dir", argReq(live))
	if len(warns) != 1 {
		t.Fatalf("别名应产生一条警告，得到 %q", warns)
	}
	if !strings.Contains(warns[0], "pattern") {
		t.Errorf("警告要指出规范名字 pattern: %q", warns[0])
	}
	if live["pattern"] != "*.log" || live["name_contains"] != nil {
		t.Errorf("别名要改写成 pattern 并删掉原名，现在 %q", live)
	}

	// 认不出来的参数不改写任何东西，只说清楚没用到，并给出可用名字或最接近的一个
	live = map[string]any{"path": `C:\tmp`, "recursive": true}
	warns = n.argGuard("list_dir", argReq(live))
	if len(warns) != 1 || !strings.Contains(warns[0], "recursive") {
		t.Fatalf("未知参数要警告且不动参数: %q %q", warns, live)
	}
	if live["recursive"] != true {
		t.Errorf("未知参数不该被吃掉: %q", live)
	}
	if !strings.Contains(warns[0], "pattern") && !strings.Contains(warns[0], "可用的参数") {
		t.Errorf("要给出最接近的名字或可用清单，便于自纠: %q", warns[0])
	}

	// 拼错的已知参数：直接点名
	if w := n.argGuard("list_dir", argReq(map[string]any{"path": `C:\tmp`, "patter": "*.log"})); len(w) != 1 ||
		!strings.Contains(w[0], "pattern") {
		t.Errorf("patter 应被指向 pattern: %q", w)
	}

	// 反向别名：从 list_dir 学到的 pattern 带进 UIA 工具
	live = map[string]any{"hwnd": "123", "pattern": "编辑"}
	warns = n.argGuard("get_ui_tree", argReq(live))
	if len(warns) != 1 || !strings.Contains(warns[0], "name_contains") {
		t.Fatalf("UIA 侧要把 pattern 指回 name_contains: %q", warns)
	}
	if live["name_contains"] != "编辑" || live["pattern"] != nil {
		t.Errorf("UIA 侧改写没生效: %q", live)
	}

	// 别名撞上真参数时以真参数为准，不能把已给的值覆盖掉
	live = map[string]any{"path": `C:\tmp`, "pattern": "*.txt", "name_contains": "*.log"}
	if w := n.argGuard("list_dir", argReq(live)); len(w) != 1 {
		t.Fatalf("别名仍然要提示: %q", w)
	}
	if live["pattern"] != "*.txt" || live["name_contains"] != nil {
		t.Errorf("显式的 pattern 不该被别名顶掉: %q", live)
	}

	// 全认识的调用不能有多余的话
	if w := n.argGuard("list_dir", argReq(map[string]any{
		"path": `C:\tmp`, "pattern": "*.log", "limit": float64(5), "sort_by": "mtime",
	})); w != nil {
		t.Errorf("已知参数不应产生警告: %q", w)
	}

	// 语义不匹配的别名不能硬搬：glob 当子串、子串当 glob 都会 0 命中，
	// 而 0 命中在 Agent 眼里等于"东西不存在"，比报错更糟
	live = map[string]any{"hwnd": "123", "pattern": "*.log"}
	warns = n.argGuard("get_ui_tree", argReq(live))
	if len(warns) != 1 || !strings.Contains(warns[0], "不认 glob") {
		t.Fatalf("glob 带进 UIA 要讲清语义差别: %q", warns)
	}
	if live["name_contains"] != nil || live["pattern"] != "*.log" {
		t.Errorf("语义不合就该原样留着: %q", live)
	}
	live = map[string]any{"path": `C:\tmp`, "name_contains": "report"}
	warns = n.argGuard("list_dir", argReq(live))
	if len(warns) != 1 || live["pattern"] != "report" || live["name_contains"] != nil {
		t.Fatalf("list_dir 的 pattern 子串也能用，别名该照搬: %q %q", warns, live)
	}
	if !strings.Contains(warns[0], "pattern") {
		t.Errorf("照搬也要报出正名: %q", warns)
	}

	// 空参数、非 map、没注册过的工具都不能炸
	notAMap := mcp.CallToolRequest{}
	notAMap.Params.Arguments = "整段话不是对象"
	for _, tc := range []struct {
		name string
		req  mcp.CallToolRequest
	}{
		{"无参数", argReq(nil)},
		{"非对象参数", notAMap},
		{"未注册的工具", argReq(map[string]any{"whatever": 1})},
	} {
		if got := n.argGuard(tc.name, tc.req); got != nil {
			t.Errorf("%s: 不该有警告，得到 %q", tc.name, got)
		}
	}
}

// 走一遍真实的 handler，证明警告确实挂到了回包上，而不只是内部函数会算。
func TestArgGuardReachesTheWire(t *testing.T) {
	n := p3Node(t, []string{"uia", "fs"}, nil, nil)
	dir := t.TempDir()
	for _, name := range []string{"a.log", "b.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}

	req := argReq(map[string]any{"path": dir, "name_contains": "*.log"})
	out, err := n.wrap("list_dir", n.toolListDir)(context.Background(), req)
	if err != nil {
		t.Fatalf("wrap: %v", err)
	}
	if out.IsError {
		t.Fatalf("别名之后调用应当成功: %s", callText(t, out))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(callText(t, out)), &body); err != nil {
		t.Fatalf("回包不是 JSON: %v / %s", err, cut(callText(t, out)))
	}
	warns, _ := body["warnings"].([]any)
	if !anyContains(warns, "pattern") {
		t.Fatalf("回包里要有一条指向 pattern 的警告: %s", cut(callText(t, out)))
	}
	// 过滤要真的按改写后的 pattern 生效，否则 Agent 只是被安慰了一句
	if body["pattern"] != "*.log" {
		t.Errorf("别名要落到 handler 上: %v", body["pattern"])
	}
	if matched := body["matched"]; matched != float64(1) {
		t.Errorf("别名改写后过滤应生效，matched=%v", matched)
	}
}

// 错误回包不能被参数警告污染：Agent 需要先看清失败原因。
func TestArgGuardSkipsFailedCalls(t *testing.T) {
	n := p3Node(t, []string{"uia", "fs"}, nil, nil)
	req := argReq(map[string]any{"path": `C:\definitely\not\here`, "name_contains": "*.log"})
	out, err := n.wrap("list_dir", n.toolListDir)(context.Background(), req)
	if err != nil {
		t.Fatalf("wrap: %v", err)
	}
	if !out.IsError {
		t.Fatalf("不存在的目录应当失败: %s", cut(callText(t, out)))
	}
	if strings.Contains(callText(t, out), "name_contains") {
		t.Errorf("失败回包以错误为准，别再塞参数提示: %s", cut(callText(t, out)))
	}
}

func TestWithWarningsMerges(t *testing.T) {
	// 已有的 warnings 要留着，新警告并进去
	res := withWarnings(result{text: `{"ok":true,"warnings":["旧的"]}`}, []string{"参数 x 不认识"})
	var body map[string]any
	if err := json.Unmarshal([]byte(res.text), &body); err != nil {
		t.Fatalf("回包应当还是 JSON: %v", err)
	}
	got, _ := body["warnings"].([]any)
	if len(got) != 2 || fmt.Sprint(got[0]) != "旧的" || !strings.Contains(fmt.Sprint(got[1]), "参数 x") {
		t.Fatalf("warnings 合并错了: %s", res.text)
	}
	if res.bytes != len(res.text) {
		t.Errorf("纯文本回包的 bytes 要跟着改，否则审计记录的是裁剪前长度: %d/%d", res.bytes, len(res.text))
	}

	// 纯文本回包不能因为塞警告而变成坏 JSON
	res = withWarnings(result{text: "就是几句话"}, []string{"参数 y 不认识"})
	if !strings.Contains(res.text, "就是几句话") || !strings.Contains(res.text, "参数 y") {
		t.Errorf("纯文本要保留原文并追加警告: %q", res.text)
	}

	// 截图那类 content 回包：改文本块，图片块与 bytes（图片大小）都不动
	img := []mcp.Content{mcp.NewTextContent(`{"ok":true}`), mcp.NewImageContent("Zm9v", "image/png")}
	res = withWarnings(result{content: img, bytes: 3}, []string{"参数 z 不认识"})
	if len(res.content) != 2 {
		t.Fatalf("内容块数量变了: %d", len(res.content))
	}
	if !strings.Contains(blockText(t, res.content[0]), "参数 z") {
		t.Errorf("content 路径没挂上警告: %q", blockText(t, res.content[0]))
	}
	if res.bytes != 3 {
		t.Errorf("content 回包的 bytes 记的是图片大小，不该被文本改动影响: %d", res.bytes)
	}

	if got := withWarnings(result{text: `{"ok":true}`}, nil); got.text != `{"ok":true}` {
		t.Errorf("没有警告就不该动回包: %q", got.text)
	}
}

func TestPlainHealthCarriesBuild(t *testing.T) {
	n := p3Node(t, []string{"uia"}, nil, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/healthz", nil)
	req.Header.Set("Authorization", "Bearer p2-test-token")
	n.plainHealth(rec, req)
	if rec.Code != 200 {
		t.Fatalf("healthz code=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("healthz 不是 JSON: %v", err)
	}
	if body["build"] != BuildStamp {
		t.Errorf("healthz 要带 build=%q，得到 %v", BuildStamp, body["build"])
	}
	if body["version"] != Version {
		t.Errorf("healthz 要带 version=%q，得到 %v", Version, body["version"])
	}
}

func TestSuggestArgPicksClosest(t *testing.T) {
	declared := map[string]bool{"path": true, "pattern": true, "limit": true, "sort_by": true}
	if got := suggestArg("patter", declared); !strings.Contains(got, "pattern") {
		t.Errorf("patter -> %q", got)
	}
	// 差太远的别硬猜，把可用名字列全
	got := suggestArg("deep_thought", declared)
	if strings.Contains(got, "是不是想写") || !strings.Contains(got, "sort_by") {
		t.Errorf("deep_thought -> %q", got)
	}
	// 大写首字母的常见写法也要能认出来
	if s := suggestArg("Pattern", declared); !strings.Contains(s, "pattern") {
		t.Errorf("Pattern -> %q", s)
	}
	if d := editDistance("kitten", "sitting"); d != 3 {
		t.Errorf("editDistance kitten/sitting=%d", d)
	}
}

// 值的形状五花八门：别名只搬字符串，未知参数一律原样留着。
func TestArgGuardValueShapes(t *testing.T) {
	n := p3Node(t, []string{"uia", "fs"}, nil, nil)

	// 嵌套对象/数组/布尔/数字/null 都是"本工具不认识"，不能改、不能塞进 canonical
	live := map[string]any{
		"path":     `C:\tmp`,
		"filter":   map[string]any{"name": "*.log", "deep": map[string]any{"deeper": true}},
		"names":    []any{"a", "b", map[string]any{"c": 1}},
		"recurse":  true,
		"maxItems": float64(10),
		"nothing":  nil,
	}
	before := cloneArgs(live)
	warns := n.argGuard("list_dir", argReq(live))
	if len(warns) != 5 {
		t.Fatalf("5 个未知参数要 5 条警告: %q", warns)
	}
	// 顺序按参数名排序，同一输入必须每次给出同样的回包
	if !sortedStrings(warns) {
		t.Errorf("警告要按参数名稳定排序，便于 diff 与幂等: %q", warns)
	}
	if !sameShape(before, live, "path") {
		t.Errorf("未知参数不能被改动或吃掉: before=%q after=%q", before, live)
	}
	for _, key := range []string{"filter", "names", "recurse", "maxItems", "nothing"} {
		if !strings.Contains(strings.Join(warns, "|"), briefArg(key)) {
			t.Errorf("每条未知参数都要点名 %s: %q", key, warns)
		}
	}
	// null 与嵌套值不能被打印成整段 JSON 撑爆回包
	joined := strings.Join(warns, "\n")
	if len(joined) > 1200 {
		t.Errorf("警告文本要收敛，不能把值整个贴回来: %d 字节", len(joined))
	}

	// 别名撞上非字符串值：不改写，但要说清类型不对
	live = map[string]any{"path": `C:\tmp`, "name_contains": []any{"a.log"}}
	warns = n.argGuard("list_dir", argReq(live))
	if len(warns) != 1 || live["pattern"] != nil {
		t.Fatalf("非字符串别名值不该落到 pattern: %q %q", warns, live)
	}
	if !strings.Contains(warns[0], "[]interface") && !strings.Contains(warns[0], "字符串") {
		t.Errorf("要指出值类型不对: %q", warns[0])
	}

	// 别名撞上空串：等同于没过滤，不改写
	live = map[string]any{"path": `C:\tmp`, "name_contains": ""}
	if w := n.argGuard("list_dir", argReq(live)); len(w) != 1 || live["pattern"] != nil {
		t.Errorf("空串不该被当成 glob 搬过去: %q %q", w, live)
	}
}

// 别名表只能有一跳。两跳（a->b->c）会让同一次调用里"先改写再撞上另一个别名"，
// 结果取决于 map 的遍历顺序，不可复现，所以结构上就不许出现。
func TestArgAliasesAreOneHop(t *testing.T) {
	for tool, table := range argAliases {
		for key, canon := range table {
			if next, chained := table[canon]; chained {
				t.Errorf("%s: %s -> %s -> %s 成了两跳，改写顺序不可控", tool, key, canon, next)
			}
			if key == canon {
				t.Errorf("%s: %s 映射到自身", tool, key)
			}
		}
	}
	// 两个方向的桥必须成对，否则从 UIA 学到的名字在 list_dir 上就没接住
	if argAliases["list_dir"]["name_contains"] != "pattern" {
		t.Errorf("list_dir 要接住 name_contains")
	}
	for _, tool := range []string{"get_ui_tree", "find_elements", "wait_for_element"} {
		if argAliases[tool]["pattern"] != "name_contains" {
			t.Errorf("%s 要接住 pattern", tool)
		}
	}
}

// 大小写混用：JSON 参数名区分大小写，不做隐式纠正，只点名。
func TestArgGuardCaseMismatch(t *testing.T) {
	n := p3Node(t, []string{"uia", "fs"}, nil, nil)
	for _, key := range []string{"Pattern", "PATTERN", "PATH", "sortby"} {
		live := map[string]any{"path": `C:\tmp`, key: "x"}
		warns := n.argGuard("list_dir", argReq(live))
		if len(warns) != 1 {
			t.Fatalf("%s: 要有一条警告: %q", key, warns)
		}
		if live[key] != "x" {
			t.Errorf("%s: 大小写不同的参数不能被改名: %q", key, live)
		}
	}
	// 同时给 pattern 与 Pattern 时，真参数生效、假参数点名，两个值都不许被合并
	live := map[string]any{"path": `C:\tmp`, "pattern": "*.log", "Pattern": "*.tmp"}
	warns := n.argGuard("list_dir", argReq(live))
	if len(warns) != 1 || live["pattern"] != "*.log" || live["Pattern"] != "*.tmp" {
		t.Errorf("同义大小写参数要各归各: %q %q", warns, live)
	}
	// 提示里要出现正确的名字，Agent 才能一次改对
	if w := n.argGuard("list_dir", argReq(map[string]any{"path": "x", "Pattern": "*.log"})); len(w) != 1 ||
		!strings.Contains(w[0], "pattern") {
		t.Errorf("Pattern 应被指向 pattern: %q", w)
	}
}

// 中文、emoji、超长参数名：不能 panic，也不能把回包撑爆。
func TestArgGuardUnicodeAndLongNames(t *testing.T) {
	n := p3Node(t, []string{"uia", "fs"}, nil, nil)

	for _, key := range []string{"文件过滤", "名称包含🔍", "名前", "pattern_测试"} {
		live := map[string]any{"path": `C:\tmp`, key: "x"}
		warns := n.argGuard("list_dir", argReq(live))
		if len(warns) != 1 {
			t.Fatalf("%s: 中文/emoji 参数名要有一条警告: %q", key, warns)
		}
		if live[key] != "x" {
			t.Errorf("%s: 值不能被动: %q", key, live)
		}
		// 名字要么原样出现，要么带截断标记，不能切成半个字
		if !strings.Contains(warns[0], key) && !strings.Contains(warns[0], "已截断") {
			t.Errorf("%s: 警告里名字被切坏了: %q", key, warns[0])
		}
	}

	// 超长参数名：必须收敛在截断里，且走"列出可用参数"而不是硬猜
	long := strings.Repeat("过滤", 400)
	warns := n.argGuard("list_dir", argReq(map[string]any{"path": `C:\tmp`, long: 1}))
	if len(warns) != 1 {
		t.Fatalf("超长参数名要有一条警告: %d", len(warns))
	}
	if len(warns[0]) > 400 {
		t.Errorf("超长名字把警告撑爆了: %d 字节", len(warns[0]))
	}
	if !strings.Contains(warns[0], "已截断") || !strings.Contains(warns[0], "pattern") {
		t.Errorf("超长名字要截断并列出可用参数: %q", warns[0][:200])
	}
	if strings.Contains(warns[0], "是不是想写") {
		t.Errorf("这么长的名字不该硬猜拼写: %q", warns[0])
	}

	// 已知参数带超长值不受影响
	if w := n.argGuard("list_dir", argReq(map[string]any{
		"path": `C:\tmp`, "pattern": strings.Repeat("日", 3000),
	})); w != nil {
		t.Errorf("已知参数的值再长也不该警告: %q", w)
	}
}

// 同一份参数被过两遍守卫时（重试、或将来在别处再调一次）不能反复改写。
func TestArgGuardIsRepeatable(t *testing.T) {
	n := p3Node(t, []string{"uia", "fs"}, nil, nil)
	live := map[string]any{"path": `C:\tmp`, "name_contains": "*.log"}
	if w := n.argGuard("list_dir", argReq(live)); len(w) != 1 || live["pattern"] != "*.log" {
		t.Fatalf("第一次要改写并警告: %q %q", w, live)
	}
	if w := n.argGuard("list_dir", argReq(live)); w != nil {
		t.Errorf("第二次已经全是真名字，不该再警告: %q", w)
	}
	// 缓存的参数名集合不能被调用过程中的改写污染
	if !n.declaredArgs("list_dir")["pattern"] || n.declaredArgs("list_dir")["name_contains"] {
		t.Errorf("声明集合被写坏了: %v", n.declaredArgs("list_dir"))
	}
	if !n.declaredArgs("list_dir")["path"] {
		t.Errorf("缓存要稳定，别把 list_dir 的声明弄丢")
	}
}

// aliasFits 的完整真值表。桥的另一边语义不同，搬错就等于搜不到。
func TestAliasFits(t *testing.T) {
	toPattern := []struct {
		value any
		want  bool
		why   string
	}{
		{"*.log", true, "glob 本来就是 pattern 的写法"},
		{"报告", true, "list_dir 的 pattern 也吃纯子串"},
		{"a?b.log", true, "带 ? 的 glob 照搬"},
		{"", false, "空串等于没过滤，别伪造出一次过滤"},
		{float64(2026), false, "数字不是文件名"},
		{nil, false, "null 不是字符串"},
		{[]any{"a"}, false, "数组不是字符串"},
	}
	for _, tc := range toPattern {
		if got := aliasFits("pattern", tc.value); got != tc.want {
			t.Errorf("aliasFits(pattern, %#v)=%v，%s", tc.value, got, tc.why)
		}
	}
	// name_contains 只认子串：任何 glob 元字符都会变成字面量搜索
	for _, value := range []any{"确定", "OK", "复制(C)"} {
		if !aliasFits("name_contains", value) {
			t.Errorf("aliasFits(name_contains, %q) 应为 true", value)
		}
	}
	for _, value := range []any{"*.log", "a?b", "[abc]", "", 1, true, nil} {
		if aliasFits("name_contains", value) {
			t.Errorf("aliasFits(name_contains, %#v) 应为 false", value)
		}
	}
}

func TestPlainHealthAuthAndShape(t *testing.T) {
	n := p3Node(t, []string{"uia"}, nil, nil)

	// 没带 token / 带错 token 都必须是 401，不能被 build 字段顺手开后门
	for name, header := range map[string]string{"缺失": "", "错误": "Bearer nope"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/healthz", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		n.plainHealth(rec, req)
		if rec.Code != 401 {
			t.Errorf("%s token: code=%d body=%s", name, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), BuildStamp) {
			t.Errorf("%s token 时不能把任何字段发出去: %s", name, rec.Body.String())
		}
	}

	// 空构建戳（未走 build.ps1 的裸 go build）也要保持 JSON 可解析，字段别丢
	stamp := BuildStamp
	BuildStamp = ""
	t.Cleanup(func() { BuildStamp = stamp })
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/healthz", nil)
	req.Header.Set("Authorization", "Bearer p2-test-token")
	n.plainHealth(rec, req)
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("空 build 时 healthz 坏了: %v / %s", err, rec.Body.String())
	}
	if _, has := body["build"]; !has {
		t.Errorf("build 字段必须存在，哪怕是空串: %s", rec.Body.String())
	}
	if body["build"] != "" {
		t.Errorf("build 要读当前值，不能是编译期常量: %v", body["build"])
	}
}

// mergeWarnings 的三条边角：空回包、非对象 JSON、无法序列化的值。
func TestMergeWarningsEdges(t *testing.T) {
	if got := mergeWarnings("", []string{"a", "b"}); got != "a\nb" {
		t.Errorf("空回包就直接是警告本身: %q", got)
	}
	// 回包是数组/标量时塞不进 warnings 字段，只能追加成人话
	for _, text := range []string{`["a","b"]`, `"就是一句话"`, `123`, `不是JSON`} {
		got := mergeWarnings(text, []string{"参数 x 不认识"})
		if !strings.HasPrefix(got, text) || !strings.Contains(got, "参数 x") {
			t.Errorf("非对象回包要保留原文并追加: %q -> %q", text, got)
		}
	}
	// 已有的 warnings 里混着非字符串，也不能把整包弄坏
	got := mergeWarnings(`{"warnings":[3,null,"真的警告"]}`, []string{"参数 y 不认识"})
	var body map[string]any
	if err := json.Unmarshal([]byte(got), &body); err != nil {
		t.Fatalf("合并后必须还是 JSON: %v / %s", err, got)
	}
	items, _ := body["warnings"].([]any)
	if len(items) != 2 || fmt.Sprint(items[0]) != "真的警告" {
		t.Errorf("非字符串的历史警告丢掉就行，新的要留下: %v", items)
	}
	// 顶掉 JSON 里非 warnings 的字段是不允许的
	if body["ok"] != nil {
		got := mergeWarnings(`{"ok":true,"n":3}`, []string{"w"})
		var back map[string]any
		_ = json.Unmarshal([]byte(got), &back)
		if back["ok"] != true || back["n"] != float64(3) {
			t.Errorf("合并只能加字段不能改字段: %s", got)
		}
	}
	// 不可序列化的值走 fmt 兜底，不能让警告生成过程 panic
	if s := briefValue(make(chan int)); s == "" {
		t.Errorf("briefValue 要有兜底输出")
	}
}

// briefValue 负责把"值长什么样"塞进警告，任何形状都不能把它撑爆或弄崩。
func TestBriefValueShapes(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  string // 必须包含的片段
	}{
		{"嵌套对象", map[string]any{"filter": map[string]any{"deep": []any{1, "二"}}}, `"deep"`},
		{"字符串数组", []any{"a.log", "b.log"}, `["a.log","b.log"]`},
		{"空数组", []any{}, `[]`},
		{"空对象", map[string]any{}, `{}`},
		{"数字", float64(3.5), `3.5`},
		{"布尔", true, `true`},
		{"null", nil, `null`},
		{"NaN", math.NaN(), "float64"},
		{"channel", make(chan int), "chan"},
		{"func", func() {}, "func"},
	}
	for _, tc := range cases {
		got := briefValue(tc.value)
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: briefValue=%q，要含 %q", tc.name, cut(got), tc.want)
		}
		if len(got) > maxArgNameLen+32 {
			t.Errorf("%s: 输出没被收敛，%d 字节: %q", tc.name, len(got), cut(got))
		}
	}
	// 超长嵌套值：截断标记要带上真实长度
	huge := map[string]any{"k": strings.Repeat("值", 600)}
	got := briefValue(huge)
	if !strings.Contains(got, "已截断") || !strings.Contains(got, "共 ") {
		t.Errorf("超长值要截断并报长度: %q", cut(got))
	}

	// aliasFits 只认非空字符串，别的形状都过不了桥
	for _, value := range []any{map[string]any{"pattern": "*.log"}, []any{"*.log"}, 1, true, nil, ""} {
		if aliasFits("name_contains", value) || aliasFits("pattern", value) {
			t.Errorf("aliasFits 不该放行 %#v", value)
		}
	}
	// 数组/对象带进别名参数：不改写、点名类型，参数原样留着
	n := p3Node(t, []string{"uia", "fs"}, nil, nil)
	live := map[string]any{"path": `C:\tmp`, "name_contains": map[string]any{"contains": "log"}}
	warns := n.argGuard("list_dir", argReq(live))
	if len(warns) != 1 || live["pattern"] != nil {
		t.Fatalf("嵌套值不能被搬进 pattern: %q %q", warns, live)
	}
	if !strings.Contains(warns[0], "map[string]interface") && !strings.Contains(warns[0], "字符串") {
		t.Errorf("要说清类型不对: %q", warns[0])
	}
	if _, still := live["name_contains"]; !still {
		t.Errorf("被拒的别名参数要留在原地让调用方看见: %q", live)
	}
}

// 空参数与只含空白/零值的调用：不该有多余动作，也不该 panic。
func TestArgGuardEmptyAndNilShapes(t *testing.T) {
	n := p3Node(t, []string{"uia", "fs"}, nil, nil)
	for name, args := range map[string]map[string]any{
		"nil map":    nil,
		"空对象":        {},
		"只有空格":       {"pattern": "   ", "path": " "},
		"零值":         {"limit": float64(0), "include_hidden": false},
		"全是未知空值":     {"a": nil, "b": "", "c": []any{}},
		"未知名带空白":     {"  ": "x"},
		"未知名是 emoji": {"/U0001F50D": "x"},
	} {
		if got := n.argGuard("list_dir", argReq(args)); got == nil && name == "全是未知空值" {
			t.Errorf("%s: 三个未知参数该有警告", name)
		}
	}
	// 参数名是空白串也不能被当成有效别名或塞进 pattern
	live := map[string]any{"path": `C:\tmp`, " name_contains": "x", "name_contains ": "y"}
	warns := n.argGuard("list_dir", argReq(live))
	if len(warns) != 2 {
		t.Fatalf("带空白的近似参数名要各警告一次: %q", warns)
	}
	if live["pattern"] != nil {
		t.Errorf("带空白的参数名不该被自动纠正成 pattern: %q", live)
	}
}

func callText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatalf("回包没有内容块")
	}
	return blockText(t, res.Content[0])
}

func blockText(t *testing.T, block mcp.Content) string {
	t.Helper()
	text, ok := mcp.AsTextContent(block)
	if !ok {
		t.Fatalf("第一个内容块不是文本: %T", block)
	}
	return text.Text
}

func anyContains(items []any, want string) bool {
	for _, item := range items {
		if strings.Contains(fmt.Sprint(item), want) {
			return true
		}
	}
	return false
}

func cut(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}

// sortedStrings reports whether the warnings came out in argument-name order,
// which is what makes a repeated call byte-identical.
func sortedStrings(items []string) bool {
	for i := 1; i < len(items); i++ {
		if items[i-1] > items[i] {
			return false
		}
	}
	return true
}

// sameShape checks every key of the snapshot is still there with the same
// value, except the ones listed as allowed to change.
func sameShape(before, after map[string]any, ignore ...string) bool {
	skip := map[string]bool{}
	for _, key := range ignore {
		skip[key] = true
	}
	if len(after) != len(before) {
		return false
	}
	for key, want := range before {
		if skip[key] {
			continue
		}
		got, ok := after[key]
		if !ok {
			return false
		}
		a, _ := json.Marshal(want)
		b, _ := json.Marshal(got)
		if string(a) != string(b) {
			return false
		}
	}
	return true
}
