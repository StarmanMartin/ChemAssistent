package views

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	separatorTag = "@@" // Constants.SEPARATOR_TAG: text-formula's "<table field>@@<column>"
	// MaxRaw clips an unknown field's non-text value to this many characters.
	MaxRaw = 500
)

var durationLabels = map[string]string{"d": "day(s)", "h": "hour(s)", "min": "min(s)", "s": "sec(s)"} // DateTimeRange.js

// gs is element_generic._s: a scalar as display text (booleans Yes/No, lists and dicts "").
func gs(value any) string {
	switch x := value.(type) {
	case nil:
		return ""
	case bool:
		if x {
			return "Yes"
		}
		return "No"
	case string:
		return pyStrip(x)
	}
	if _, isNum, _ := numberKind(value); isNum {
		return FmtNumber(value, MWDigits)
	}
	return ""
}

// rawText is element_generic._raw: any value as text, for field types this code does not know.
func rawText(value any) string {
	text := gs(value)
	if text != "" || value == nil {
		return text
	}
	switch value.(type) {
	case string, bool:
		return text
	}
	if _, isNum, _ := numberKind(value); isNum {
		return text
	}
	text = pyJSONDump(value)
	if runes := []rune(text); len(runes) > MaxRaw {
		return string(runes[:MaxRaw]) + "..."
	}
	return text
}

// IsGeneric is true for the JSON of a generic element: it carries its layers.
func IsGeneric(data any) bool {
	m := dict(data)
	return m != nil && isDict(dict(m["properties"])["layers"])
}

// -- units -------------------------------------------------------------------------

// UnitLabel is the label chem-units' genUnit() gives for a unit key of a unit
// system (the system's first unit when the key is empty; an unknown key is
// shown as it is).
func UnitLabel(system, key any) string {
	var units []unitEntry
	name := strOr(system)
	for _, s := range unitSystems {
		if s.name == name {
			units = s.units
			break
		}
	}
	k := strOr(key)
	if k == "" {
		if len(units) > 0 {
			return units[0].label
		}
		return ""
	}
	for _, u := range units {
		if u.key == k {
			return u.label
		}
	}
	for _, s := range unitSystems {
		for _, u := range s.units {
			if u.key == k {
				return u.label
			}
		}
	}
	return k
}

// -- conditions --------------------------------------------------------------------

func truthyText(value any) string {
	if value == nil {
		return ""
	}
	return pyStrip(str(value))
}

// pyEq is a == b for decoded JSON values.
func pyEq(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if x, ok := a.(string); ok {
		y, ok := b.(string)
		return ok && x == y
	}
	toNum := func(v any) (float64, bool) {
		if b, ok := v.(bool); ok {
			if b {
				return 1, true
			}
			return 0, true
		}
		f, isNum, _ := numberKind(v)
		return f, isNum
	}
	if x, ok := toNum(a); ok {
		y, ok := toNum(b)
		return ok && x == y
	}
	if _, ok := b.(string); ok {
		return false
	}
	return pyRepr(a) == pyRepr(b)
}

func layerFields(layers map[string]any, layerKey any) []any {
	key, ok := layerKey.(string)
	if !ok {
		return nil
	}
	return list(dict(layers[key])["fields"])
}

// findField is the first dict in fields whose "field" equals name.
func findField(fields []any, name any) map[string]any {
	for _, f := range fields {
		if m := dict(f); m != nil && pyEq(m["field"], name) {
			return m
		}
	}
	return nil
}

func conditionMet(target, cond map[string]any) bool {
	value := cond["value"]
	kind := target["type"]
	switch {
	case eqStr(kind, "checkbox"):
		current, isBool := target["value"].(bool)
		if !isBool {
			current = false // a truthy non-bool is neither True nor False
		}
		truthyNonBool := !isBool && truthy(target["value"])
		if wanted, ok := value.(bool); ok {
			return !truthyNonBool && current == wanted
		}
		text := "false"
		if truthy(value) {
			text = str(value)
		}
		text = strings.ToLower(pyStrip(text))
		switch text {
		case "false", "no", "f", "0":
			return !truthyNonBool && !current
		case "true", "yes", "t", "1":
			return isBool && current
		}
		return false
	case eqStr(kind, "select") || eqStr(kind, "text") || eqStr(kind, "ontology-select"):
		return truthyText(target["value"]) == truthyText(value)
	case eqStr(kind, "select-multi"):
		wanted := truthyText(value)
		var chosen []string
		for _, sub := range list(target["sub_fields"]) {
			if m := dict(sub); m != nil {
				chosen = append(chosen, truthyText(m["value"]))
			}
		}
		if wanted == "" {
			return len(chosen) == 0
		}
		for _, c := range chosen {
			if c == wanted {
				return true
			}
		}
		return false
	}
	return false
}

func operatorValue(v any) (float64, bool) {
	if b, ok := v.(bool); ok {
		if b {
			return 1, true
		}
		return 0, true
	}
	f, isNum, _ := numberKind(v)
	return f, isNum
}

// ShowProperties is generic-ui-core's showProperties: (shown, label of the
// matching condition). An item (field or layer) without `cond_fields` is shown;
// conditions on the same field form one group (any of them may match);
// `cond_operator` 1 = any group matches (default), 0 = none, 9 = all.
func ShowProperties(item map[string]any, layers map[string]any) (bool, string) {
	conds := list(item["cond_fields"])
	if len(conds) == 0 {
		return true, ""
	}
	operator := 1.0
	if item["cond_operator"] != nil {
		if f, ok := operatorValue(item["cond_operator"]); ok {
			operator = f
		} else {
			operator = math.NaN()
		}
	}
	var order []string
	groups := map[string][]map[string]any{}
	for _, c := range conds {
		cond := dict(c)
		if !truthy(cond["field"]) {
			return true, ""
		}
		key := pyRepr(cond["layer"]) + "\x00" + pyRepr(cond["field"])
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], cond)
	}
	matched := 0
	for _, key := range order {
		var hit map[string]any
		for _, cond := range groups[key] {
			target := findField(layerFields(layers, cond["layer"]), cond["field"])
			if conditionMet(target, cond) {
				hit = cond
				break
			}
		}
		if hit != nil {
			matched++
			if operator == 1 {
				return true, strOr(hit["label"])
			}
		}
	}
	switch operator {
	case 0:
		return matched == 0, ""
	case 9:
		return matched == len(order), ""
	}
	return false, ""
}

// visible is visibility-handler.js: the item's own conditions hold and every
// field it depends on is shown itself (a cycle hides it). ownLayer nil = a layer.
func visible(item map[string]any, ownLayer *string, layers map[string]any, seen []string) (bool, string) {
	if ownLayer != nil { // a field; layers have no key of their own to guard against
		mark := *ownLayer + "\x00" + pyRepr(item["field"])
		for _, s := range seen {
			if s == mark {
				return false, strOr(item["label"])
			}
		}
		seen = append(append([]string{}, seen...), mark)
	}
	shown, label := ShowProperties(item, layers)
	if !shown {
		return false, label
	}
	for _, c := range list(item["cond_fields"]) {
		cond := dict(c)
		target := findField(layerFields(layers, cond["layer"]), cond["field"])
		if target != nil {
			layer := str(cond["layer"])
			if ok, _ := visible(target, &layer, layers, seen); !ok {
				return false, label
			}
		}
	}
	return true, label
}

// -- formulas ------------------------------------------------------------------------

var tokenPattern = regexp.MustCompile(`^\s*(?:(\d+\.?\d*(?:[eE][+-]?\d+)?|\.\d+)|([A-Za-z_][A-Za-z0-9_]*)|(\*\*|[-+*/^%(),]))`)

type token struct{ kind, text string }

var errFormula = errors.New("bad formula")

func tokens(text string) ([]token, error) {
	text = strings.TrimRightFunc(text, pySpace)
	var out []token
	for pos := 0; pos < len(text); {
		match := tokenPattern.FindStringSubmatch(text[pos:])
		if match == nil {
			return nil, errFormula
		}
		switch {
		case match[1] != "":
			out = append(out, token{"num", match[1]})
		case match[2] != "":
			out = append(out, token{"name", match[2]})
		default:
			out = append(out, token{"op", match[3]})
		}
		pos += len(match[0])
	}
	return out, nil
}

var formulaConstants = map[string]float64{"pi": math.Pi, "e": math.E}

type formulaParser struct {
	tokens []token
	values map[string]float64
	pos    int
}

func (p *formulaParser) peek() *token {
	if p.pos < len(p.tokens) {
		return &p.tokens[p.pos]
	}
	return nil
}

func (p *formulaParser) take(op string) bool {
	if t := p.peek(); t != nil && t.kind == "op" && t.text == op {
		p.pos++
		return true
	}
	return false
}

func (p *formulaParser) evaluate() (float64, error) {
	value, err := p.expr()
	if err != nil {
		return 0, err
	}
	if p.peek() != nil {
		return 0, errFormula
	}
	return value, nil
}

func (p *formulaParser) expr() (float64, error) {
	value, err := p.term()
	if err != nil {
		return 0, err
	}
	for {
		switch {
		case p.take("+"):
			v, err := p.term()
			if err != nil {
				return 0, err
			}
			value += v
		case p.take("-"):
			v, err := p.term()
			if err != nil {
				return 0, err
			}
			value -= v
		default:
			return value, nil
		}
	}
}

func (p *formulaParser) term() (float64, error) {
	value, err := p.unary()
	if err != nil {
		return 0, err
	}
	for {
		switch {
		case p.take("*"):
			v, err := p.unary()
			if err != nil {
				return 0, err
			}
			value *= v
		case p.take("/"):
			divisor, err := p.unary()
			if err != nil {
				return 0, err
			}
			if divisor != 0 {
				value /= divisor
			} else {
				value = math.Inf(1)
			}
		case p.take("%"):
			divisor, err := p.unary()
			if err != nil {
				return 0, err
			}
			if divisor == 0 {
				value = math.NaN()
			} else if value, err = mathResult(math.Mod(value, divisor), value, divisor); err != nil {
				return 0, err
			}
		default:
			return value, nil
		}
	}
}

func (p *formulaParser) unary() (float64, error) {
	switch {
	case p.take("-"):
		v, err := p.unary()
		return -v, err
	case p.take("+"):
		return p.unary()
	}
	return p.power()
}

func (p *formulaParser) power() (float64, error) {
	base, err := p.atom()
	if err != nil {
		return 0, err
	}
	if p.take("^") || p.take("**") {
		exponent, err := p.unary()
		if err != nil {
			return 0, err
		}
		return mathResult(math.Pow(base, exponent), base, exponent)
	}
	return base, nil
}

// mathResult is the check Python's math module makes: a NaN from numbers is a
// domain error, an infinity from finite numbers an overflow.
func mathResult(result float64, inputs ...float64) (float64, error) {
	anyNaN, allFinite := false, true
	for _, in := range inputs {
		anyNaN = anyNaN || math.IsNaN(in)
		allFinite = allFinite && !math.IsNaN(in) && !math.IsInf(in, 0)
	}
	if math.IsNaN(result) && !anyNaN {
		return 0, errFormula
	}
	if math.IsInf(result, 0) && allFinite {
		return 0, errFormula
	}
	return result, nil
}

func (p *formulaParser) atom() (float64, error) {
	t := p.peek()
	if t == nil {
		return 0, errFormula
	}
	p.pos++
	switch t.kind {
	case "num":
		return strconv.ParseFloat(t.text, 64)
	case "name":
		if p.take("(") {
			first, err := p.expr()
			if err != nil {
				return 0, err
			}
			args := []float64{first}
			for p.take(",") {
				arg, err := p.expr()
				if err != nil {
					return 0, err
				}
				args = append(args, arg)
			}
			if !p.take(")") {
				return 0, errFormula
			}
			return callFormula(t.text, args)
		}
		if v, ok := p.values[t.text]; ok {
			return v, nil
		}
		if v, ok := formulaConstants[t.text]; ok {
			return v, nil
		}
		return 0, nil
	}
	if t.text == "(" {
		value, err := p.expr()
		if err != nil {
			return 0, err
		}
		if !p.take(")") {
			return 0, errFormula
		}
		return value, nil
	}
	return 0, errFormula
}

// callFormula is FORMULA_FUNCTIONS: abs sqrt exp log log10 sin cos tan round floor ceil min max pow
// (a wrong number of arguments is an error, as in Python).
func callFormula(name string, args []float64) (float64, error) {
	one := func(f func(float64) float64) (float64, error) {
		if len(args) != 1 {
			return 0, errFormula
		}
		return mathResult(f(args[0]), args[0])
	}
	whole := func(f func(float64) float64) (float64, error) {
		if len(args) != 1 || math.IsNaN(args[0]) || math.IsInf(args[0], 0) {
			return 0, errFormula
		}
		return f(args[0]), nil
	}
	switch name {
	case "abs":
		if len(args) != 1 {
			return 0, errFormula
		}
		return math.Abs(args[0]), nil
	case "sqrt":
		return one(math.Sqrt)
	case "exp":
		return one(math.Exp)
	case "log":
		if len(args) == 2 {
			if args[1] == 1 || args[0] <= 0 || args[1] <= 0 {
				return 0, errFormula
			}
			return mathResult(math.Log(args[0])/math.Log(args[1]), args[0], args[1])
		}
		return one(math.Log)
	case "log10":
		return one(math.Log10)
	case "sin":
		return one(math.Sin)
	case "cos":
		return one(math.Cos)
	case "tan":
		return one(math.Tan)
	case "round":
		return whole(math.RoundToEven)
	case "floor":
		return whole(math.Floor)
	case "ceil":
		return whole(math.Ceil)
	case "min", "max":
		result := args[0]
		for _, a := range args[1:] {
			if (name == "min" && a < result) || (name == "max" && a > result) {
				result = a
			}
		}
		return result, nil
	case "pow":
		if len(args) != 2 {
			return 0, errFormula
		}
		return mathResult(math.Pow(args[0], args[1]), args[0], args[1])
	}
	return 0, errFormula
}

func floatOr0(value any) float64 {
	if !truthy(value) {
		return 0
	}
	switch x := value.(type) {
	case bool:
		return 1
	case string:
		if f, ok := pyFloat(x); ok {
			return f
		}
		return 0
	}
	if f, isNum, _ := numberKind(value); isNum {
		return f
	}
	return 0
}

// pyRound is round(x, digits) for a float.
func pyRound(x float64, digits int) float64 {
	if digits >= 0 {
		f, err := strconv.ParseFloat(strconv.FormatFloat(x, 'f', digits, 64), 64)
		if err != nil {
			return x
		}
		return f
	}
	scale := math.Pow(10, float64(-digits))
	return math.RoundToEven(x/scale) * scale
}

// FormulaValue is PropCalculate.js: the formula evaluated with the integer /
// system-defined fields of the layer, rounded to `decimal` places (default 5).
// "" when it cannot be computed.
func FormulaValue(field, layer map[string]any) string {
	formula := strOr(field["formula"])
	if pyStrip(formula) == "" {
		return ""
	}
	values := map[string]float64{}
	for _, other := range list(layer["fields"]) {
		if m := dict(other); m != nil && (eqStr(m["type"], "integer") || eqStr(m["type"], "system-defined")) {
			values[str(m["field"])] = floatOr0(m["value"])
		}
	}
	digits := 5
	if d := field["decimal"]; d != nil {
		var f float64
		var ok bool
		switch x := d.(type) {
		case string:
			f, ok = pyFloat(x)
		case bool:
			ok, f = true, map[bool]float64{true: 1}[x]
		default:
			f, ok = numberKindFloat(d)
		}
		if ok && !math.IsNaN(f) && !math.IsInf(f, 0) && int(f) != 0 {
			digits = int(f)
		}
	}
	toks, err := tokens(formula)
	if err != nil {
		return ""
	}
	parser := &formulaParser{tokens: toks, values: values}
	result, err := parser.evaluate()
	if err != nil || math.IsNaN(result) || math.IsInf(result, 0) {
		return ""
	}
	return FmtNumber(pyRound(result, digits), digits)
}

// TextFormulaValue is GenTextFormula: the values of the referenced fields (or a
// table's column) joined, every non-empty value followed by its separator.
func TextFormulaValue(field map[string]any, layers map[string]any) string {
	var parts []string
	for _, s := range list(field["text_sub_fields"]) {
		sub := dict(s)
		name := strOr(get(sub, "field"))
		if name == "" {
			continue
		}
		separator := ""
		if get(sub, "separator") != nil {
			separator = str(sub["separator"])
		}
		fields := layerFields(layers, get(sub, "layer"))
		if tag := "[" + separatorTag + "]"; strings.Contains(name, tag) {
			pair := strings.Split(name, tag)
			if len(pair) != 2 {
				continue
			}
			var table map[string]any
			for _, f := range fields {
				if m := dict(f); m != nil && eqStr(m["field"], pair[0]) && eqStr(m["type"], "table") {
					table = m
					break
				}
			}
			for _, row := range list(get(table, "sub_values")) {
				cell := get(dict(row), pair[1])
				if cell != nil && !eqStr(cell, "") {
					parts = append(parts, cellText(cell), separator)
				}
			}
		} else {
			var target map[string]any
			for _, f := range fields {
				if m := dict(f); m != nil && eqStr(m["field"], name) {
					target = m
					break
				}
			}
			if truthy(target) {
				if v := target["value"]; v != nil && !eqStr(v, "") && !isZeroish(v) {
					parts = append(parts, rawText(v), separator)
				}
			}
		}
	}
	return pyStrip(strings.Join(parts, ""))
}

func isZeroish(v any) bool {
	switch x := v.(type) {
	case bool:
		return !x
	}
	f, isNum, _ := numberKind(v)
	return isNum && f == 0
}

// -- field values ----------------------------------------------------------------------

func options(selectOptions map[string]any, system any) []map[string]any {
	return dicts(get(dict(selectOptions[strOr(system)]), "options"))
}

func optionLabel(selectOptions map[string]any, system, key any) string {
	text := gs(key)
	for _, option := range options(selectOptions, system) {
		if gs(option["key"]) == text {
			if label := gs(option["label"]); label != "" {
				return label
			}
			return text
		}
	}
	return text
}

// quantity is (value, unit label) of a system-defined value; ("", "") without a value.
func quantity(value, system, key any) (string, string) {
	text := gs(value)
	if text == "" {
		return "", ""
	}
	return text, UnitLabel(system, key)
}

// cellText is a table cell or sub-value as text (a drag value shows its label).
func cellText(cell any) string {
	if m := dict(cell); m != nil {
		inner := m["value"]
		if d := dict(inner); d != nil {
			return dragLabel(d)
		}
		text, unit := quantity(inner, nil, m["value_system"])
		if _, has := m["value_system"]; !has {
			unit = ""
		}
		return join2(text, unit)
	}
	return gs(cell)
}

func dragLabel(value map[string]any) string {
	if s := gs(value["el_label"]); s != "" {
		return s
	}
	if s := gs(value["el_name"]); s != "" {
		return s
	}
	return gs(value["el_short_label"])
}

// dragTarget is the Target the panel can open for a dropped element (nil for a molecule).
func dragTarget(value map[string]any) Target {
	id := value["el_id"]
	if !isPyInt(id) {
		return nil
	}
	kind := strOr(value["el_type"])
	if kind == "element" {
		kind = strOr(value["el_klass"])
	}
	if kind == "" || kind == "molecule" {
		return nil
	}
	return Target{"type": kind, "id": plain(id)}
}

func fileNames(value any) string {
	var names []string
	for _, item := range list(get(dict(value), "files")) {
		m := dict(item)
		name, label := gs(get(m, "filename")), gs(get(m, "label"))
		if name != "" {
			if label != "" && label != name {
				names = append(names, name+" ("+label+")")
			} else {
				names = append(names, name)
			}
		}
	}
	return strings.Join(names, ", ")
}

// groupText is input-group: the labels, numbers, texts and quantities of its
// sub-fields in order; "" unless one of them holds a value.
func groupText(field map[string]any, selectOptions map[string]any) string {
	var parts []string
	filled := false
	for _, s := range list(field["sub_fields"]) {
		sub := dict(s)
		switch {
		case eqStr(get(sub, "type"), "label"):
			parts = append(parts, gs(get(sub, "value")))
		case eqStr(get(sub, "type"), "system-defined"):
			text, unit := quantity(sub["value"], sub["option_layers"], sub["value_system"])
			filled = filled || text != ""
			parts = append(parts, join2(text, unit))
		case eqStr(get(sub, "type"), "select"):
			text := optionLabel(selectOptions, get(sub, "option_layers"), get(sub, "value"))
			filled = filled || text != ""
			parts = append(parts, text)
		default:
			text := rawText(get(sub, "value"))
			filled = filled || text != ""
			parts = append(parts, text)
		}
	}
	if !filled {
		return ""
	}
	return join2(parts...)
}

func rangeValue(field map[string]any) string {
	subs := map[string]map[string]any{}
	for _, s := range list(field["sub_fields"]) {
		sub := dict(s)
		subs[gs(get(sub, "col_name"))] = sub
	}
	start, stop := gs(get(subs["timeStart"], "value")), gs(get(subs["timeStop"], "value"))
	duration := subs["duration"]
	length := gs(get(duration, "value"))
	text := ""
	if start != "" || stop != "" {
		text = start + " - " + stop
	}
	if length != "" {
		unit := durationLabels[strOr(get(duration, "value_system"), "d")]
		length = pyStrip(length + " " + unit)
		if text != "" {
			text = text + " (" + length + ")"
		} else {
			text = length
		}
	}
	return text
}

// tableSection is TableRecord.js: the columns are the sub-fields (`col_name`), the rows `sub_values`.
func tableSection(title string, field map[string]any, selectOptions map[string]any) Section {
	var subs []map[string]any
	for _, s := range list(field["sub_fields"]) {
		subs = append(subs, dict(s))
	}
	if len(subs) == 0 {
		return nil
	}
	columns := make([]string, len(subs))
	for i, sub := range subs {
		columns[i] = gs(get(sub, "col_name"))
		if columns[i] == "" {
			columns[i] = fmt.Sprintf("Column %d", i+1)
		}
	}
	var rows [][]any
	var targets []Target
	for _, r := range list(field["sub_values"]) {
		row := dict(r)
		cells := make([]any, 0, len(subs))
		var target Target
		for _, sub := range subs {
			var cell any
			if id, ok := sub["id"].(string); ok {
				cell = get(row, id)
			}
			kind := sub["type"]
			switch {
			case eqStr(kind, "select"):
				cells = append(cells, optionLabel(selectOptions, sub["option_layers"], cell))
			case eqStr(kind, "system-defined"):
				value := dict(cell)
				var inner any
				if _, has := value["value"]; has {
					inner = value["value"]
				} else if value == nil {
					inner = cell
				}
				system := value["value_system"]
				if !truthy(system) {
					system = sub["value_system"]
				}
				text, unit := quantity(inner, sub["option_layers"], system)
				cells = append(cells, join2(text, unit))
			default:
				cells = append(cells, cellText(cell))
				if inner := dict(get(dict(cell), "value")); target == nil && inner != nil &&
					(eqStr(kind, "drag_sample") || eqStr(kind, "drag_element")) {
					target = dragTarget(inner)
				}
			}
		}
		rows = append(rows, cells)
		targets = append(targets, target)
	}
	return Table(title, columns, rows, targets)
}

// fieldRows is (fields-section rows, further sections) of one field; both may be empty.
func fieldRows(field, layer, layers, selectOptions map[string]any, label, title string) ([]Row, []Section) {
	kind := strOr(field["type"], "text")
	value := field["value"]
	switch {
	case kind == "wf-next" || kind == "dummy" || kind == "label":
		return nil, nil
	case kind == "table":
		return nil, []Section{tableSection(title+" · "+label, field, selectOptions)}
	case strings.HasPrefix(kind, "drag_") || kind == "sys-reaction":
		drag := dict(value)
		text := dragLabel(drag)
		target := dragTarget(drag)
		if target != nil && text != "" {
			return nil, []Section{Table(title+" · "+label, []string{"Label", "Type"},
				[][]any{{text, strings.ReplaceAll(str(target["type"]), "_", " ")}}, []Target{target})}
		}
		return []Row{R(label, text)}, nil
	case kind == "checkbox":
		text := ""
		if b, ok := value.(bool); ok {
			text = "No"
			if b {
				text = "Yes"
			}
		}
		return []Row{R(label, text)}, nil
	case kind == "select":
		return []Row{R(label, optionLabel(selectOptions, field["option_layers"], value))}, nil
	case kind == "select-multi":
		var chosen []string
		for _, sub := range list(field["sub_fields"]) {
			if c := optionLabel(selectOptions, field["option_layers"], get(dict(sub), "value")); c != "" {
				chosen = append(chosen, c)
			}
		}
		return []Row{R(label, strings.Join(chosen, ", "))}, nil
	case kind == "system-defined":
		text, unit := quantity(value, field["option_layers"], field["value_system"])
		return []Row{R(label, text, unit)}, nil
	case kind == "input-group":
		return []Row{R(label, groupText(field, selectOptions))}, nil
	case kind == "datetime-range":
		return []Row{R(label, rangeValue(field))}, nil
	case kind == "upload":
		return []Row{R(label, fileNames(value))}, nil
	case kind == "formula-field":
		computed := FormulaValue(field, layer)
		rows := []Row{R(label, computed)}
		adjusted := gs(value)
		if strings.ToLower(str(field["canAdjust"])) == "true" && adjusted != "" && adjusted != computed {
			rows = append(rows, R(label+" (adjusted)", adjusted))
		}
		return rows, nil
	case kind == "text-formula":
		return []Row{R(label, TextFormulaValue(field, layers))}, nil
	case kind == "ontology-select":
		text := gs(value)
		name := ""
		first := text
		if before, after, found := strings.Cut(text, "|"); found {
			name, first = pyStrip(after), pyStrip(before)
		}
		if name == "" {
			name = first
		}
		return []Row{R(label, name)}, nil
	}
	return []Row{R(label, rawText(value))}, nil // text, textarea, integer, number, date, datetime and unknown types
}

// -- layers ------------------------------------------------------------------------------

func position(item any) float64 {
	if f, isNum, _ := numberKind(get(dict(item), "position")); isNum {
		return f
	}
	return 0
}

// orderedLayers are the layers in the web client's order: `position`, then `wf_position`.
func orderedLayers(layers map[string]any) []map[string]any {
	var found []map[string]any
	for _, key := range keysOf(layers) {
		layer := dict(layers[key])
		if layer == nil {
			continue
		}
		copied := make(map[string]any, len(layer)+1)
		for k, v := range layer {
			copied[k] = v
		}
		if truthy(layer["key"]) {
			copied["key"] = layer["key"]
		} else {
			copied["key"] = key
		}
		found = append(found, copied)
	}
	wf := func(layer map[string]any) float64 { f, _ := number(layer["wf_position"]); return f }
	sort.SliceStable(found, func(i, j int) bool {
		if pi, pj := position(found[i]), position(found[j]); pi != pj {
			return pi < pj
		}
		return wf(found[i]) < wf(found[j])
	})
	return found
}

// MergedSelectOptions is the `select_options` of the element, its segment or its
// class (the first source that has an option list for a name wins).
func MergedSelectOptions(sources ...any) map[string]any {
	merged := map[string]any{}
	for _, source := range sources {
		options := dict(get(dict(source), "select_options"))
		for _, name := range keysOf(options) {
			if _, has := merged[name]; !has {
				merged[name] = options[name]
			}
		}
	}
	return merged
}

func layerSections(layer, layers, selectOptions map[string]any, prefix string) []Section {
	label := gs(layer["label"])
	if label == "" {
		label = gs(layer["key"])
	}
	title := label
	if prefix != "" {
		title = prefix + " · " + label
	}
	var rows []Row
	var extra []Section
	fields := list(layer["fields"])
	order := make([]int, len(fields))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return position(fields[order[a]]) < position(fields[order[b]]) })
	layerKey := str(layer["key"])
	for _, index := range order {
		field := dict(fields[index])
		if field == nil {
			continue
		}
		shown, condLabel := visible(field, &layerKey, layers, nil)
		if !shown {
			continue
		}
		name := condLabel
		if name == "" {
			name = gs(field["label"])
		}
		if name == "" {
			name = gs(field["field"])
		}
		newRows, newExtra := fieldRows(field, layer, layers, selectOptions, name, title)
		rows = append(rows, newRows...)
		extra = append(extra, newExtra...)
	}
	return presentSections(append([]Section{Fields(title, rows)}, extra...)...)
}

// PropertiesSections are the sections of a `properties` dict (layers, in order).
func PropertiesSections(properties, selectOptions map[string]any, prefix string) []Section {
	layers := dict(get(properties, "layers"))
	sections := []Section{}
	for _, layer := range orderedLayers(layers) {
		if ok, _ := visible(layer, nil, layers, nil); !ok {
			continue
		}
		sections = append(sections, layerSections(layer, layers, selectOptions, prefix)...)
	}
	return sections
}

// -- the views ------------------------------------------------------------------------------

// GenericView is the view model of a generic element. klass (the class
// definition from the server's all_classes) is optional: the element carries its
// `element_klass`.
func GenericView(data map[string]any, images map[string]Image, url string, klass map[string]any) Model {
	properties := dict(data["properties"])
	if !truthy(klass) {
		klass = dict(data["element_klass"])
	}
	options := MergedSelectOptions(properties, get(klass, "properties_release"), data["properties_release"])
	shortLabel := gs(data["short_label"])
	name := gs(data["name"])
	if name == "" {
		name = shortLabel
	}
	version := gs(get(properties, "version"))
	if version == "" {
		version = gs(get(klass, "version"))
	}
	var parts []string
	for _, part := range []string{gs(get(klass, "label")), ifDiff(shortLabel, name), ifSet("version ", version)} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return Model{"type": strOr(data["type"], get(klass, "name")), "id": plain(data["id"]), "updated_at": gs(data["updated_at"]),
		"title": name, "subtitle": strings.Join(parts, " · "), "url": url, "image": nil,
		"sections": PropertiesSections(properties, options, ""), "notes": []string{}}
}

func ifDiff(label, name string) string {
	if label != name {
		return label
	}
	return ""
}

func ifSet(prefix, value string) string {
	if value == "" {
		return ""
	}
	return prefix + value
}

// SegmentSections are the generic segments of any element (`data["segments"]`)
// as sections titled "<segment label> · <layer label>".
func SegmentSections(data map[string]any) []Section {
	sections := []Section{}
	for _, s := range list(get(data, "segments")) {
		segment := dict(s)
		properties := dict(get(segment, "properties"))
		if !truthy(get(properties, "layers")) || dict(get(properties, "layers")) == nil {
			continue
		}
		options := MergedSelectOptions(properties, get(segment, "properties_release"))
		prefix := gs(get(segment, "klass_label"))
		if prefix == "" {
			prefix = "Segment"
		}
		sections = append(sections, PropertiesSections(properties, options, prefix)...)
	}
	return sections
}
