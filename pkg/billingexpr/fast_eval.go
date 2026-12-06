package billingexpr

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/expr-lang/expr/ast"
	"github.com/tidwall/gjson"
)

type fastOp uint8

const (
	opFloat fastOp = iota
	opInt
	opBool
	opStr
	opNil
	opVar
	opNeg
	opPos
	opNot
	opAdd
	opSub
	opMul
	opDiv
	opLT
	opLE
	opGT
	opGE
	opEQ
	opNE
	opAnd
	opOr
	opCond
	opCallTier
	opCallFixed
	opCallTrace
	opCallTraceInt
	opCallHeader
	opCallParam
	opCallUsage
	opCallHas
	opCallHour
	opCallMinute
	opCallWeekday
	opCallMonth
	opCallDay
	opCallMax
	opCallMin
	opCallAbs
	opCallCeil
	opCallFloor
)

type fastVarID uint8

const (
	varP fastVarID = iota
	varC
	varLen
	varCR
	varCC
	varCC1h
	varCC12h
	varImg
	varImgCR
	varImgO
	varAI
	varAO
	varImageCount
)

type fastNode struct {
	op    fastOp
	varID fastVarID
	i     int64
	f     float64
	b     bool
	s     string
	a     int32 // child 0 index
	bIdx  int32 // child 1 index
	cIdx  int32 // child 2 index
	simpleParam bool // true when opCallParam has a simple top-level literal key
}

type fastProgram struct {
	nodes []fastNode
	root  int32
}

type fastValKind uint8

const (
	fvNil fastValKind = iota
	fvFloat
	fvInt
	fvBool
	fvStr
	fvAny
)

type fastVal struct {
	kind fastValKind
	f    float64
	i    int64
	b    bool
	s    string
	a    any
}

func compileFastProgram(root ast.Node) *fastProgram {
	if root == nil {
		return nil
	}
	var p fastProgram
	p.nodes = make([]fastNode, 0, 32)
	idx, ok := p.compileNode(root)
	if !ok {
		return nil
	}
	p.root = idx
	return &p
}

func (p *fastProgram) emit(n fastNode) int32 {
	idx := int32(len(p.nodes))
	p.nodes = append(p.nodes, n)
	return idx
}

func isSimpleTopLevelParam(path string) bool {
	if len(path) == 0 {
		return false
	}
	for i := 0; i < len(path); i++ {
		c := path[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (p *fastProgram) compileNode(node ast.Node) (int32, bool) {
	switch n := node.(type) {
	case *ast.FloatNode:
		return p.emit(fastNode{op: opFloat, f: n.Value}), true
	case *ast.IntegerNode:
		return p.emit(fastNode{op: opInt, i: int64(n.Value)}), true
	case *ast.BoolNode:
		return p.emit(fastNode{op: opBool, b: n.Value}), true
	case *ast.StringNode:
		return p.emit(fastNode{op: opStr, s: n.Value}), true
	case *ast.NilNode:
		return p.emit(fastNode{op: opNil}), true
	case *ast.IdentifierNode:
		var vid fastVarID
		switch n.Value {
		case "p":
			vid = varP
		case "c":
			vid = varC
		case "len":
			vid = varLen
		case "cr":
			vid = varCR
		case "cc":
			vid = varCC
		case "cc1h":
			vid = varCC1h
		case "cc12h":
			vid = varCC12h
		case "img":
			vid = varImg
		case "img_cr":
			vid = varImgCR
		case "img_o":
			vid = varImgO
		case "ai":
			vid = varAI
		case "ao":
			vid = varAO
		case "image_count":
			vid = varImageCount
		default:
			return -1, false
		}
		return p.emit(fastNode{op: opVar, varID: vid}), true
	case *ast.UnaryNode:
		sub, ok := p.compileNode(n.Node)
		if !ok {
			return -1, false
		}
		switch n.Operator {
		case "-":
			return p.emit(fastNode{op: opNeg, a: sub}), true
		case "+":
			return p.emit(fastNode{op: opPos, a: sub}), true
		case "!", "not":
			return p.emit(fastNode{op: opNot, a: sub}), true
		default:
			return -1, false
		}
	case *ast.BinaryNode:
		l, ok := p.compileNode(n.Left)
		if !ok {
			return -1, false
		}
		r, ok := p.compileNode(n.Right)
		if !ok {
			return -1, false
		}
		var op fastOp
		switch n.Operator {
		case "+":
			op = opAdd
		case "-":
			op = opSub
		case "*":
			op = opMul
		case "/":
			op = opDiv
		case "<":
			op = opLT
		case "<=":
			op = opLE
		case ">":
			op = opGT
		case ">=":
			op = opGE
		case "==":
			op = opEQ
		case "!=":
			op = opNE
		case "&&", "and":
			op = opAnd
		case "||", "or":
			op = opOr
		default:
			return -1, false
		}
		return p.emit(fastNode{op: op, a: l, bIdx: r}), true
	case *ast.ConditionalNode:
		cond, ok := p.compileNode(n.Cond)
		if !ok {
			return -1, false
		}
		e1, ok := p.compileNode(n.Exp1)
		if !ok {
			return -1, false
		}
		e2, ok := p.compileNode(n.Exp2)
		if !ok {
			return -1, false
		}
		return p.emit(fastNode{op: opCond, a: cond, bIdx: e1, cIdx: e2}), true
	case *ast.CallNode:
		callee, ok := n.Callee.(*ast.IdentifierNode)
		if !ok {
			return -1, false
		}
		switch callee.Value {
		case "tier":
			if len(n.Arguments) != 2 {
				return -1, false
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			a1, ok1 := p.compileNode(n.Arguments[1])
			if !ok0 || !ok1 {
				return -1, false
			}
			return p.emit(fastNode{op: opCallTier, a: a0, bIdx: a1}), true
		case "fixed":
			if len(n.Arguments) != 1 {
				return -1, false
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			if !ok0 {
				return -1, false
			}
			return p.emit(fastNode{op: opCallFixed, a: a0}), true
		case requestRuleTraceFunction:
			if len(n.Arguments) != 3 {
				return -1, false
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			a1, ok1 := p.compileNode(n.Arguments[1])
			a2, ok2 := p.compileNode(n.Arguments[2])
			if !ok0 || !ok1 || !ok2 {
				return -1, false
			}
			return p.emit(fastNode{op: opCallTrace, a: a0, bIdx: a1, cIdx: a2}), true
		case requestRuleTraceIntFunction:
			if len(n.Arguments) != 3 {
				return -1, false
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			a1, ok1 := p.compileNode(n.Arguments[1])
			a2, ok2 := p.compileNode(n.Arguments[2])
			if !ok0 || !ok1 || !ok2 {
				return -1, false
			}
			return p.emit(fastNode{op: opCallTraceInt, a: a0, bIdx: a1, cIdx: a2}), true
		case "header":
			if len(n.Arguments) != 1 {
				return -1, false
			}
			if str, ok := n.Arguments[0].(*ast.StringNode); ok {
				return p.emit(fastNode{op: opCallHeader, a: -1, s: strings.ToLower(strings.TrimSpace(str.Value))}), true
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			if !ok0 {
				return -1, false
			}
			return p.emit(fastNode{op: opCallHeader, a: a0}), true
		case "param":
			if len(n.Arguments) != 1 {
				return -1, false
			}
			if str, ok := n.Arguments[0].(*ast.StringNode); ok {
				trimmed := strings.TrimSpace(str.Value)
				return p.emit(fastNode{op: opCallParam, a: -1, s: trimmed, simpleParam: isSimpleTopLevelParam(trimmed)}), true
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			if !ok0 {
				return -1, false
			}
			return p.emit(fastNode{op: opCallParam, a: a0}), true
		case "u":
			if len(n.Arguments) != 1 {
				return -1, false
			}
			if str, ok := n.Arguments[0].(*ast.StringNode); ok {
				return p.emit(fastNode{op: opCallUsage, a: -1, s: strings.TrimSpace(str.Value)}), true
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			if !ok0 {
				return -1, false
			}
			return p.emit(fastNode{op: opCallUsage, a: a0}), true
		case "has":
			if len(n.Arguments) != 2 {
				return -1, false
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			a1, ok1 := p.compileNode(n.Arguments[1])
			if !ok0 || !ok1 {
				return -1, false
			}
			return p.emit(fastNode{op: opCallHas, a: a0, bIdx: a1}), true
		case "hour", "minute", "weekday", "month", "day":
			if len(n.Arguments) != 1 {
				return -1, false
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			if !ok0 {
				return -1, false
			}
			var op fastOp
			switch callee.Value {
			case "hour":
				op = opCallHour
			case "minute":
				op = opCallMinute
			case "weekday":
				op = opCallWeekday
			case "month":
				op = opCallMonth
			case "day":
				op = opCallDay
			}
			return p.emit(fastNode{op: op, a: a0}), true
		case "max", "min":
			if len(n.Arguments) != 2 {
				return -1, false
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			a1, ok1 := p.compileNode(n.Arguments[1])
			if !ok0 || !ok1 {
				return -1, false
			}
			op := opCallMax
			if callee.Value == "min" {
				op = opCallMin
			}
			return p.emit(fastNode{op: op, a: a0, bIdx: a1}), true
		case "abs", "ceil", "floor":
			if len(n.Arguments) != 1 {
				return -1, false
			}
			a0, ok0 := p.compileNode(n.Arguments[0])
			if !ok0 {
				return -1, false
			}
			op := opCallAbs
			if callee.Value == "ceil" {
				op = opCallCeil
			} else if callee.Value == "floor" {
				op = opCallFloor
			}
			return p.emit(fastNode{op: op, a: a0}), true
		}
	}
	return -1, false
}

type fastEvalCtx struct {
	params     TokenParams
	imageCount float64
	request    RequestInput
	trace      TraceResult
}

func (p *fastProgram) evalFloat(idx int32, ctx *fastEvalCtx) (float64, bool) {
	n := &p.nodes[idx]
	switch n.op {
	case opFloat:
		return n.f, true
	case opInt:
		return float64(n.i), true
	case opVar:
		switch n.varID {
		case varP:
			return ctx.params.P, true
		case varC:
			return ctx.params.C, true
		case varLen:
			return ctx.params.Len, true
		case varCR:
			return ctx.params.CR, true
		case varCC:
			return ctx.params.CC, true
		case varCC1h:
			return ctx.params.CC1h, true
		case varCC12h:
			return ctx.params.CC12h, true
		case varImg:
			return ctx.params.Img, true
		case varImgCR:
			return ctx.params.ImgCR, true
		case varImgO:
			return ctx.params.ImgO, true
		case varAI:
			return ctx.params.AI, true
		case varAO:
			return ctx.params.AO, true
		case varImageCount:
			return ctx.imageCount, true
		}
		return 0, false
	case opNeg:
		v, ok := p.evalFloat(n.a, ctx)
		return -v, ok
	case opPos:
		return p.evalFloat(n.a, ctx)
	case opAdd:
		l, ok := p.evalFloat(n.a, ctx)
		if !ok {
			return 0, false
		}
		r, ok := p.evalFloat(n.bIdx, ctx)
		return l + r, ok
	case opSub:
		l, ok := p.evalFloat(n.a, ctx)
		if !ok {
			return 0, false
		}
		r, ok := p.evalFloat(n.bIdx, ctx)
		return l - r, ok
	case opMul:
		l, ok := p.evalFloat(n.a, ctx)
		if !ok {
			return 0, false
		}
		r, ok := p.evalFloat(n.bIdx, ctx)
		return l * r, ok
	case opDiv:
		l, ok := p.evalFloat(n.a, ctx)
		if !ok {
			return 0, false
		}
		r, ok := p.evalFloat(n.bIdx, ctx)
		return l / r, ok
	case opCond:
		cond, ok := p.evalBool(n.a, ctx)
		if !ok {
			return 0, false
		}
		if cond {
			return p.evalFloat(n.bIdx, ctx)
		}
		return p.evalFloat(n.cIdx, ctx)
	case opCallTier:
		nameNode := &p.nodes[n.a]
		var name string
		if nameNode.op == opStr {
			name = nameNode.s
		} else {
			nv, ok := p.eval(n.a, ctx)
			if !ok || nv.kind != fvStr {
				return 0, false
			}
			name = nv.s
		}
		f, ok := p.evalFloat(n.bIdx, ctx)
		if !ok {
			return 0, false
		}
		ctx.trace.MatchedTier = name
		ctx.trace.Cost = f
		return f, true
	case opCallFixed:
		amount, ok := p.evalFloat(n.a, ctx)
		if !ok {
			return 0, false
		}
		ctx.trace.BillingUnit = BillingUnitRequest
		a := amount
		ctx.trace.FixedPrice = &a
		return amount * 1_000_000, true
	case opCallTrace, opCallTraceInt:
		idxNode := &p.nodes[n.a]
		if idxNode.op != opInt {
			return 0, false
		}
		matched, ok := p.evalBool(n.bIdx, ctx)
		if !ok {
			return 0, false
		}
		ri := int(idxNode.i)
		if matched && ri >= 0 && ri < len(ctx.trace.RequestRules) {
			ctx.trace.RequestRules[ri].Matched = true
		}
		if matched {
			return p.evalFloat(n.cIdx, ctx)
		}
		return 1, true
	case opCallMax:
		l, ok := p.evalFloat(n.a, ctx)
		if !ok {
			return 0, false
		}
		r, ok := p.evalFloat(n.bIdx, ctx)
		return math.Max(l, r), ok
	case opCallMin:
		l, ok := p.evalFloat(n.a, ctx)
		if !ok {
			return 0, false
		}
		r, ok := p.evalFloat(n.bIdx, ctx)
		return math.Min(l, r), ok
	case opCallAbs:
		v, ok := p.evalFloat(n.a, ctx)
		return math.Abs(v), ok
	case opCallCeil:
		v, ok := p.evalFloat(n.a, ctx)
		return math.Ceil(v), ok
	case opCallFloor:
		v, ok := p.evalFloat(n.a, ctx)
		return math.Floor(v), ok
	default:
		v, ok := p.eval(idx, ctx)
		if !ok {
			return 0, false
		}
		return toFloat(v)
	}
}

func (p *fastProgram) evalBool(idx int32, ctx *fastEvalCtx) (bool, bool) {
	n := &p.nodes[idx]
	switch n.op {
	case opBool:
		return n.b, true
	case opNot:
		v, ok := p.evalBool(n.a, ctx)
		return !v, ok
	case opAnd:
		l, ok := p.evalBool(n.a, ctx)
		if !ok || !l {
			return false, ok
		}
		return p.evalBool(n.bIdx, ctx)
	case opOr:
		l, ok := p.evalBool(n.a, ctx)
		if !ok || l {
			return true, ok
		}
		return p.evalBool(n.bIdx, ctx)
	case opLT, opLE, opGT, opGE:
		if lf, okL := p.evalFloat(n.a, ctx); okL {
			if rf, okR := p.evalFloat(n.bIdx, ctx); okR {
				switch n.op {
				case opLT:
					return lf < rf, true
				case opLE:
					return lf <= rf, true
				case opGT:
					return lf > rf, true
				case opGE:
					return lf >= rf, true
				}
			}
		}
	}
	v, ok := p.eval(idx, ctx)
	if !ok || v.kind != fvBool {
		return false, false
	}
	return v.b, true
}

func toFloat(v fastVal) (float64, bool) {
	switch v.kind {
	case fvFloat:
		return v.f, true
	case fvInt:
		return float64(v.i), true
	default:
		return 0, false
	}
}

func anyToFastVal(v any) fastVal {
	if v == nil {
		return fastVal{kind: fvNil}
	}
	switch x := v.(type) {
	case float64:
		return fastVal{kind: fvFloat, f: x}
	case float32:
		return fastVal{kind: fvFloat, f: float64(x)}
	case int:
		return fastVal{kind: fvInt, i: int64(x)}
	case int64:
		return fastVal{kind: fvInt, i: x}
	case int32:
		return fastVal{kind: fvInt, i: int64(x)}
	case uint64:
		return fastVal{kind: fvFloat, f: float64(x)}
	case string:
		return fastVal{kind: fvStr, s: x}
	case bool:
		return fastVal{kind: fvBool, b: x}
	default:
		return fastVal{kind: fvAny, a: v}
	}
}

func (p *fastProgram) eval(idx int32, ctx *fastEvalCtx) (fastVal, bool) {
	n := &p.nodes[idx]
	switch n.op {
	case opFloat:
		return fastVal{kind: fvFloat, f: n.f}, true
	case opInt:
		return fastVal{kind: fvInt, i: n.i}, true
	case opBool:
		return fastVal{kind: fvBool, b: n.b}, true
	case opStr:
		return fastVal{kind: fvStr, s: n.s}, true
	case opNil:
		return fastVal{kind: fvNil}, true
	case opVar:
		var f float64
		switch n.varID {
		case varP:
			f = ctx.params.P
		case varC:
			f = ctx.params.C
		case varLen:
			f = ctx.params.Len
		case varCR:
			f = ctx.params.CR
		case varCC:
			f = ctx.params.CC
		case varCC1h:
			f = ctx.params.CC1h
		case varCC12h:
			f = ctx.params.CC12h
		case varImg:
			f = ctx.params.Img
		case varImgCR:
			f = ctx.params.ImgCR
		case varImgO:
			f = ctx.params.ImgO
		case varAI:
			f = ctx.params.AI
		case varAO:
			f = ctx.params.AO
		case varImageCount:
			f = ctx.imageCount
		}
		return fastVal{kind: fvFloat, f: f}, true
	case opNeg:
		v, ok := p.eval(n.a, ctx)
		if !ok {
			return fastVal{}, false
		}
		switch v.kind {
		case fvFloat:
			return fastVal{kind: fvFloat, f: -v.f}, true
		case fvInt:
			return fastVal{kind: fvInt, i: -v.i}, true
		default:
			return fastVal{}, false
		}
	case opPos:
		v, ok := p.eval(n.a, ctx)
		if !ok || (v.kind != fvFloat && v.kind != fvInt) {
			return fastVal{}, false
		}
		return v, true
	case opNot:
		v, ok := p.eval(n.a, ctx)
		if !ok || v.kind != fvBool {
			return fastVal{}, false
		}
		return fastVal{kind: fvBool, b: !v.b}, true
	case opAdd:
		l, ok := p.eval(n.a, ctx)
		if !ok {
			return fastVal{}, false
		}
		r, ok := p.eval(n.bIdx, ctx)
		if !ok {
			return fastVal{}, false
		}
		if l.kind == fvFloat && r.kind == fvFloat {
			return fastVal{kind: fvFloat, f: l.f + r.f}, true
		}
		if l.kind == fvInt && r.kind == fvInt {
			return fastVal{kind: fvInt, i: l.i + r.i}, true
		}
		if l.kind == fvStr && r.kind == fvStr {
			return fastVal{kind: fvStr, s: l.s + r.s}, true
		}
		lf, okL := toFloat(l)
		rf, okR := toFloat(r)
		if !okL || !okR {
			return fastVal{}, false
		}
		return fastVal{kind: fvFloat, f: lf + rf}, true
	case opSub:
		l, ok := p.eval(n.a, ctx)
		if !ok {
			return fastVal{}, false
		}
		r, ok := p.eval(n.bIdx, ctx)
		if !ok {
			return fastVal{}, false
		}
		if l.kind == fvFloat && r.kind == fvFloat {
			return fastVal{kind: fvFloat, f: l.f - r.f}, true
		}
		if l.kind == fvInt && r.kind == fvInt {
			return fastVal{kind: fvInt, i: l.i - r.i}, true
		}
		lf, okL := toFloat(l)
		rf, okR := toFloat(r)
		if !okL || !okR {
			return fastVal{}, false
		}
		return fastVal{kind: fvFloat, f: lf - rf}, true
	case opMul:
		l, ok := p.eval(n.a, ctx)
		if !ok {
			return fastVal{}, false
		}
		r, ok := p.eval(n.bIdx, ctx)
		if !ok {
			return fastVal{}, false
		}
		if l.kind == fvFloat && r.kind == fvFloat {
			return fastVal{kind: fvFloat, f: l.f * r.f}, true
		}
		if l.kind == fvInt && r.kind == fvInt {
			return fastVal{kind: fvInt, i: l.i * r.i}, true
		}
		lf, okL := toFloat(l)
		rf, okR := toFloat(r)
		if !okL || !okR {
			return fastVal{}, false
		}
		return fastVal{kind: fvFloat, f: lf * rf}, true
	case opDiv:
		l, ok := p.eval(n.a, ctx)
		if !ok {
			return fastVal{}, false
		}
		r, ok := p.eval(n.bIdx, ctx)
		if !ok {
			return fastVal{}, false
		}
		lf, okL := toFloat(l)
		rf, okR := toFloat(r)
		if !okL || !okR {
			return fastVal{}, false
		}
		return fastVal{kind: fvFloat, f: lf / rf}, true
	case opLT, opLE, opGT, opGE:
		l, ok := p.eval(n.a, ctx)
		if !ok {
			return fastVal{}, false
		}
		r, ok := p.eval(n.bIdx, ctx)
		if !ok {
			return fastVal{}, false
		}
		lf, okL := toFloat(l)
		rf, okR := toFloat(r)
		if okL && okR {
			var res bool
			switch n.op {
			case opLT:
				res = lf < rf
			case opLE:
				res = lf <= rf
			case opGT:
				res = lf > rf
			case opGE:
				res = lf >= rf
			}
			return fastVal{kind: fvBool, b: res}, true
		}
		if l.kind == fvStr && r.kind == fvStr {
			var res bool
			switch n.op {
			case opLT:
				res = l.s < r.s
			case opLE:
				res = l.s <= r.s
			case opGT:
				res = l.s > r.s
			case opGE:
				res = l.s >= r.s
			}
			return fastVal{kind: fvBool, b: res}, true
		}
		return fastVal{}, false
	case opEQ, opNE:
		l, ok := p.eval(n.a, ctx)
		if !ok {
			return fastVal{}, false
		}
		r, ok := p.eval(n.bIdx, ctx)
		if !ok {
			return fastVal{}, false
		}
		eq, ok := fastEqual(l, r)
		if !ok {
			return fastVal{}, false
		}
		if n.op == opNE {
			eq = !eq
		}
		return fastVal{kind: fvBool, b: eq}, true
	case opAnd:
		l, ok := p.eval(n.a, ctx)
		if !ok || l.kind != fvBool {
			return fastVal{}, false
		}
		if !l.b {
			return fastVal{kind: fvBool, b: false}, true
		}
		r, ok := p.eval(n.bIdx, ctx)
		if !ok || r.kind != fvBool {
			return fastVal{}, false
		}
		return fastVal{kind: fvBool, b: r.b}, true
	case opOr:
		l, ok := p.eval(n.a, ctx)
		if !ok || l.kind != fvBool {
			return fastVal{}, false
		}
		if l.b {
			return fastVal{kind: fvBool, b: true}, true
		}
		r, ok := p.eval(n.bIdx, ctx)
		if !ok || r.kind != fvBool {
			return fastVal{}, false
		}
		return fastVal{kind: fvBool, b: r.b}, true
	case opCond:
		cond, ok := p.eval(n.a, ctx)
		if !ok || cond.kind != fvBool {
			return fastVal{}, false
		}
		if cond.b {
			return p.eval(n.bIdx, ctx)
		}
		return p.eval(n.cIdx, ctx)
	case opCallTier:
		nameV, ok := p.eval(n.a, ctx)
		if !ok || nameV.kind != fvStr {
			return fastVal{}, false
		}
		valV, ok := p.eval(n.bIdx, ctx)
		if !ok {
			return fastVal{}, false
		}
		f, ok := toFloat(valV)
		if !ok {
			return fastVal{}, false
		}
		ctx.trace.MatchedTier = nameV.s
		ctx.trace.Cost = f
		return fastVal{kind: fvFloat, f: f}, true
	case opCallFixed:
		valV, ok := p.eval(n.a, ctx)
		if !ok {
			return fastVal{}, false
		}
		amount, ok := toFloat(valV)
		if !ok {
			return fastVal{}, false
		}
		ctx.trace.BillingUnit = BillingUnitRequest
		a := amount
		ctx.trace.FixedPrice = &a
		return fastVal{kind: fvFloat, f: amount * 1_000_000}, true
	case opCallTrace:
		idxV, ok0 := p.eval(n.a, ctx)
		mV, ok1 := p.eval(n.bIdx, ctx)
		multV, ok2 := p.eval(n.cIdx, ctx)
		if !ok0 || !ok1 || !ok2 || idxV.kind != fvInt || mV.kind != fvBool {
			return fastVal{}, false
		}
		mult, ok := toFloat(multV)
		if !ok {
			return fastVal{}, false
		}
		ri := int(idxV.i)
		if mV.b && ri >= 0 && ri < len(ctx.trace.RequestRules) {
			ctx.trace.RequestRules[ri].Matched = true
		}
		if mV.b {
			return fastVal{kind: fvFloat, f: mult}, true
		}
		return fastVal{kind: fvFloat, f: 1}, true
	case opCallTraceInt:
		idxV, ok0 := p.eval(n.a, ctx)
		mV, ok1 := p.eval(n.bIdx, ctx)
		multV, ok2 := p.eval(n.cIdx, ctx)
		if !ok0 || !ok1 || !ok2 || idxV.kind != fvInt || mV.kind != fvBool || multV.kind != fvInt {
			return fastVal{}, false
		}
		ri := int(idxV.i)
		if mV.b && ri >= 0 && ri < len(ctx.trace.RequestRules) {
			ctx.trace.RequestRules[ri].Matched = true
		}
		if mV.b {
			return fastVal{kind: fvInt, i: multV.i}, true
		}
		return fastVal{kind: fvInt, i: 1}, true
	case opCallHeader:
		var key string
		if n.a < 0 {
			key = n.s
		} else {
			kv, ok := p.eval(n.a, ctx)
			if !ok || kv.kind != fvStr {
				return fastVal{}, false
			}
			key = strings.ToLower(strings.TrimSpace(kv.s))
		}
		return fastVal{kind: fvStr, s: lookupHeaderFast(ctx.request.Headers, key)}, true
	case opCallParam:
		if n.a < 0 {
			if n.s == "" || len(ctx.request.Body) == 0 {
				return fastVal{kind: fvNil}, true
			}
			if n.simpleParam {
				if v, handled := lookupTopLevelJSONParam(ctx.request.Body, n.s); handled {
					return v, true
				}
			}
			res := gjson.GetBytes(ctx.request.Body, n.s)
			if !res.Exists() {
				return fastVal{kind: fvNil}, true
			}
			return anyToFastVal(res.Value()), true
		}
		pv, ok := p.eval(n.a, ctx)
		if !ok || pv.kind != fvStr {
			return fastVal{}, false
		}
		path := strings.TrimSpace(pv.s)
		if path == "" || len(ctx.request.Body) == 0 {
			return fastVal{kind: fvNil}, true
		}
		res := gjson.GetBytes(ctx.request.Body, path)
		if !res.Exists() {
			return fastVal{kind: fvNil}, true
		}
		return anyToFastVal(res.Value()), true
	case opCallUsage:
		if ctx.request.Usage == nil {
			return fastVal{kind: fvNil}, true
		}
		var key string
		if n.a < 0 {
			key = n.s
		} else {
			kv, ok := p.eval(n.a, ctx)
			if !ok || kv.kind != fvStr {
				return fastVal{}, false
			}
			key = strings.TrimSpace(kv.s)
		}
		return anyToFastVal(ctx.request.Usage[key]), true
	case opCallHas:
		srcV, ok0 := p.eval(n.a, ctx)
		subV, ok1 := p.eval(n.bIdx, ctx)
		if !ok0 || !ok1 || subV.kind != fvStr {
			return fastVal{}, false
		}
		if srcV.kind == fvNil || subV.s == "" {
			return fastVal{kind: fvBool, b: false}, true
		}
		if srcV.kind == fvStr {
			return fastVal{kind: fvBool, b: strings.Contains(srcV.s, subV.s)}, true
		}
		var s string
		switch srcV.kind {
		case fvFloat:
			s = fmt.Sprint(srcV.f)
		case fvInt:
			s = strconv.FormatInt(srcV.i, 10)
		case fvBool:
			s = strconv.FormatBool(srcV.b)
		case fvAny:
			s = fmt.Sprint(srcV.a)
		}
		return fastVal{kind: fvBool, b: strings.Contains(s, subV.s)}, true
	case opCallHour, opCallMinute, opCallWeekday, opCallMonth, opCallDay:
		tzV, ok := p.eval(n.a, ctx)
		if !ok || tzV.kind != fvStr {
			return fastVal{}, false
		}
		t := timeInZoneCached(tzV.s)
		var out int64
		switch n.op {
		case opCallHour:
			out = int64(t.Hour())
		case opCallMinute:
			out = int64(t.Minute())
		case opCallWeekday:
			out = int64(t.Weekday())
		case opCallMonth:
			out = int64(t.Month())
		case opCallDay:
			out = int64(t.Day())
		}
		return fastVal{kind: fvInt, i: out}, true
	case opCallMax, opCallMin:
		aV, ok0 := p.eval(n.a, ctx)
		bV, ok1 := p.eval(n.bIdx, ctx)
		if !ok0 || !ok1 {
			return fastVal{}, false
		}
		af, okA := toFloat(aV)
		bf, okB := toFloat(bV)
		if !okA || !okB {
			return fastVal{}, false
		}
		if n.op == opCallMax {
			return fastVal{kind: fvFloat, f: math.Max(af, bf)}, true
		}
		return fastVal{kind: fvFloat, f: math.Min(af, bf)}, true
	case opCallAbs, opCallCeil, opCallFloor:
		aV, ok0 := p.eval(n.a, ctx)
		if !ok0 {
			return fastVal{}, false
		}
		af, okA := toFloat(aV)
		if !okA {
			return fastVal{}, false
		}
		switch n.op {
		case opCallAbs:
			return fastVal{kind: fvFloat, f: math.Abs(af)}, true
		case opCallCeil:
			return fastVal{kind: fvFloat, f: math.Ceil(af)}, true
		default:
			return fastVal{kind: fvFloat, f: math.Floor(af)}, true
		}
	}
	return fastVal{}, false
}

func fastEqual(l, r fastVal) (bool, bool) {
	if l.kind == fvNil && r.kind == fvNil {
		return true, true
	}
	if l.kind == fvNil || r.kind == fvNil {
		return false, true
	}
	if l.kind == fvAny || r.kind == fvAny {
		return false, false
	}
	if l.kind == r.kind {
		switch l.kind {
		case fvFloat:
			return l.f == r.f, true
		case fvInt:
			return l.i == r.i, true
		case fvBool:
			return l.b == r.b, true
		case fvStr:
			return l.s == r.s, true
		}
	}
	if (l.kind == fvFloat && r.kind == fvInt) || (l.kind == fvInt && r.kind == fvFloat) {
		lf, _ := toFloat(l)
		rf, _ := toFloat(r)
		return lf == rf, true
	}
	return false, true
}

func lookupHeaderFast(headers map[string]string, lowerKey string) string {
	if len(headers) == 0 || lowerKey == "" {
		return ""
	}
	if v, ok := headers[lowerKey]; ok {
		return strings.TrimSpace(v)
	}
	for k, v := range headers {
		tk := strings.TrimSpace(k)
		if len(tk) == len(lowerKey) && strings.EqualFold(tk, lowerKey) {
			tv := strings.TrimSpace(v)
			if tv != "" {
				return tv
			}
		}
	}
	return ""
}

var locCache sync.Map // map[string]*time.Location

func timeInZoneCached(tz string) time.Time {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return time.Now().UTC()
	}
	if v, ok := locCache.Load(tz); ok {
		loc, _ := v.(*time.Location)
		if loc == nil {
			return time.Now().UTC()
		}
		return time.Now().In(loc)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		locCache.Store(tz, (*time.Location)(nil))
		return time.Now().UTC()
	}
	locCache.Store(tz, loc)
	return time.Now().In(loc)
}

func skipWS(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

func scanStrEnd(b []byte, i int) (int, bool) {
	p := i + 1
	hasEsc := false
	for p < len(b) {
		q := bytes.IndexByte(b[p:], '"')
		if q < 0 {
			return -1, hasEsc
		}
		bs := bytes.IndexByte(b[p:p+q], '\\')
		if bs < 0 {
			return p + q + 1, hasEsc
		}
		hasEsc = true
		p += bs + 2
		if p > len(b) {
			return -1, true
		}
	}
	return -1, hasEsc
}

func skipVal(b []byte, i int) int {
	if i >= len(b) {
		return -1
	}
	switch b[i] {
	case '"':
		end, _ := scanStrEnd(b, i)
		return end
	case '{', '[':
		depth := 1
		p := i + 1
		for p < len(b) && depth > 0 {
			switch b[p] {
			case '"':
				end, _ := scanStrEnd(b, p)
				if end < 0 {
					return -1
				}
				p = end
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
			p++
		}
		if depth != 0 {
			return -1
		}
		return p
	default:
		p := i
		for p < len(b) {
			switch b[p] {
			case ' ', '\t', '\n', '\r', ',', '}', ']':
				return p
			}
			p++
		}
		return p
	}
}

// lookupTopLevelJSONParam extracts a top-level scalar JSON field from b without
// allocating. Returns (val, true) when resolved, or (_, false) to fall back to gjson.
func lookupTopLevelJSONParam(b []byte, key string) (fastVal, bool) {
	p := skipWS(b, 0)
	if p >= len(b) || b[p] != '{' {
		return fastVal{}, false
	}
	p = skipWS(b, p+1)
	if p >= len(b) {
		return fastVal{}, false
	}
	if b[p] == '}' {
		return fastVal{kind: fvNil}, true
	}
	for {
		if b[p] != '"' {
			return fastVal{}, false
		}
		kStart := p
		kEnd, kEsc := scanStrEnd(b, p)
		if kEnd < 0 {
			return fastVal{}, false
		}
		p = skipWS(b, kEnd)
		if p >= len(b) || b[p] != ':' {
			return fastVal{}, false
		}
		vStart := skipWS(b, p+1)
		if vStart >= len(b) {
			return fastVal{}, false
		}
		if kEsc {
			return fastVal{}, false
		}
		if kEnd-kStart-2 == len(key) && string(b[kStart+1:kEnd-1]) == key {
			switch b[vStart] {
			case '"':
				vEnd, vEsc := scanStrEnd(b, vStart)
				if vEnd < 0 || vEsc {
					return fastVal{}, false
				}
				if vEnd-vStart <= 2 {
					return fastVal{kind: fvStr, s: ""}, true
				}
				return fastVal{kind: fvStr, s: unsafe.String(unsafe.SliceData(b[vStart+1:vEnd-1]), vEnd-vStart-2)}, true
			case 't':
				if vStart+4 <= len(b) && string(b[vStart:vStart+4]) == "true" {
					return fastVal{kind: fvBool, b: true}, true
				}
				return fastVal{}, false
			case 'f':
				if vStart+5 <= len(b) && string(b[vStart:vStart+5]) == "false" {
					return fastVal{kind: fvBool, b: false}, true
				}
				return fastVal{}, false
			case 'n':
				if vStart+4 <= len(b) && string(b[vStart:vStart+4]) == "null" {
					return fastVal{kind: fvNil}, true
				}
				return fastVal{}, false
			case '{', '[':
				return fastVal{}, false
			default:
				vEnd := skipVal(b, vStart)
				if vEnd <= vStart {
					return fastVal{}, false
				}
				f, err := strconv.ParseFloat(unsafe.String(unsafe.SliceData(b[vStart:vEnd]), vEnd-vStart), 64)
				if err != nil {
					return fastVal{}, false
				}
				return fastVal{kind: fvFloat, f: f}, true
			}
		}
		vEnd := skipVal(b, vStart)
		if vEnd < 0 {
			return fastVal{}, false
		}
		p = skipWS(b, vEnd)
		if p >= len(b) {
			return fastVal{}, false
		}
		if b[p] == ',' {
			p = skipWS(b, p+1)
			if p >= len(b) {
				return fastVal{}, false
			}
			continue
		}
		if b[p] == '}' {
			return fastVal{kind: fvNil}, true
		}
		return fastVal{}, false
	}
}
