// Package syntax contains the lexer, AST and parser for the Python subset.
package syntax

import "fmt"

// Pos is a source position (1-based line and column).
type Pos struct{ Line, Col int32 }

func (p Pos) Position() Pos { return p }

// Error is a syntax error.
type Error struct {
	File string
	Pos  Pos
	Msg  string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s:%d:%d: SyntaxError: %s", e.File, e.Pos.Line, e.Pos.Col, e.Msg)
}

type Node interface{ Position() Pos }
type Expr interface {
	Node
	expr()
}
type Stmt interface {
	Node
	stmt()
}

type Ellipsis struct{}

type (
	Name struct {
		Pos
		ID string
	}
	// Const holds nil, bool, int64, *big.Int, float64, string, []byte or Ellipsis.
	Const struct {
		Pos
		Val any
	}
	JoinedStr struct {
		Pos
		Parts []Expr // Const strings and *FormattedValue
	}
	FormattedValue struct {
		Pos
		X    Expr
		Conv byte // 0, 'r', 's', 'a'
		Spec Expr // nil, or JoinedStr/Const
	}
	BinOp struct {
		Pos
		Op   Op
		L, R Expr
	}
	UnaryOp struct {
		Pos
		Op Op
		X  Expr
	}
	BoolOp struct {
		Pos
		And  bool
		Vals []Expr
	}
	Compare struct {
		Pos
		L    Expr
		Ops  []Op
		Rest []Expr
	}
	Call struct {
		Pos
		Fn   Expr
		Args []Expr // may contain *Starred
		Kw   []Keyword
	}
	Attribute struct {
		Pos
		X    Expr
		Name string
	}
	Subscript struct {
		Pos
		X, Idx Expr
	}
	Slice struct {
		Pos
		Lo, Hi, Step Expr
	}
	List struct {
		Pos
		Elts []Expr
	}
	Tuple struct {
		Pos
		Elts []Expr
	}
	Set struct {
		Pos
		Elts []Expr
	}
	Dict struct {
		Pos
		Keys []Expr // nil key means **value
		Vals []Expr
	}
	Comp struct {
		Pos
		Kind CompKind
		Elt  Expr
		Val  Expr // for dicts
		Gens []CompFor
	}
	Lambda struct {
		Pos
		Args *Args
		Body Expr
	}
	IfExp struct {
		Pos
		Cond, Then, Else Expr
	}
	NamedExpr struct {
		Pos
		Target *Name
		Val    Expr
	}
	Starred struct {
		Pos
		X Expr
	}
	Yield struct {
		Pos
		X    Expr
		From bool
	}
)

type CompKind uint8

const (
	CompList CompKind = iota
	CompSet
	CompDict
	CompGen
)

type Keyword struct {
	Name string // empty for **x
	Val  Expr
}

type CompFor struct {
	Target Expr
	Iter   Expr
	Ifs    []Expr
}

type Arg struct {
	Pos
	Name    string
	Ann     Expr
	Default Expr
}

type Args struct {
	PosOnly int // the first PosOnly entries of Pos are positional-only
	Params  []Arg
	Vararg  *Arg
	KwOnly  []Arg
	Kwarg   *Arg
}

type (
	ExprStmt struct {
		Pos
		X Expr
	}
	Assign struct {
		Pos
		Targets []Expr
		Val     Expr
	}
	AugAssign struct {
		Pos
		Target Expr
		Op     Op
		Val    Expr
	}
	AnnAssign struct {
		Pos
		Target  Expr
		Ann     Expr
		AnnText string
		Val     Expr
	}
	Return struct {
		Pos
		X Expr
	}
	Raise struct {
		Pos
		X, Cause Expr
	}
	Del struct {
		Pos
		Targets []Expr
	}
	Pass     struct{ Pos }
	Break    struct{ Pos }
	Continue struct{ Pos }
	Global   struct {
		Pos
		Names []string
	}
	Nonlocal struct {
		Pos
		Names []string
	}
	Import struct {
		Pos
		Names []Alias
	}
	ImportFrom struct {
		Pos
		Level  int
		Module string
		Names  []Alias
	}
	If struct {
		Pos
		Cond       Expr
		Body, Else []Stmt
	}
	While struct {
		Pos
		Cond       Expr
		Body, Else []Stmt
	}
	For struct {
		Pos
		Target, Iter Expr
		Body, Else   []Stmt
	}
	Try struct {
		Pos
		Body     []Stmt
		Handlers []Handler
		Else     []Stmt
		Finally  []Stmt
	}
	With struct {
		Pos
		Items []WithItem
		Body  []Stmt
	}
	FunctionDef struct {
		Pos
		Name       string
		Args       *Args
		Returns    Expr
		Body       []Stmt
		Decorators []Expr
		TypeParams []string
	}
	ClassDef struct {
		Pos
		Name       string
		Bases      []Expr
		Kw         []Keyword
		Body       []Stmt
		Decorators []Expr
		TypeParams []string
	}
	Assert struct {
		Pos
		Cond, Msg Expr
	}
	Match struct {
		Pos
		Subject Expr
		Cases   []Case
	}
	TypeAlias struct {
		Pos
		Name string
		Val  Expr
	}
)

type Alias struct {
	Pos
	Name, As string
}
type Handler struct {
	Pos
	Type Expr
	Name string
	Body []Stmt
}
type WithItem struct {
	X      Expr
	Target Expr
}
type Case struct {
	Pos
	Pat   Pattern
	Guard Expr
	Body  []Stmt
}

type Pattern interface{ Node }
type (
	PatValue struct {
		Pos
		X Expr
	} // == comparison, or identity for None/True/False
	PatCapture struct {
		Pos
		Name string
	} // "" is the wildcard
	PatStar struct {
		Pos
		Name string
	}
	PatSeq struct {
		Pos
		Elts []Pattern
	}
	PatMap struct {
		Pos
		Keys []Expr
		Vals []Pattern
		Rest string
	}
	PatClass struct {
		Pos
		Cls    Expr
		Args   []Pattern
		KwName []string
		KwPat  []Pattern
	}
	PatOr struct {
		Pos
		Alts []Pattern
	}
	PatAs struct {
		Pos
		P    Pattern
		Name string
	}
)

func (*Name) expr()           {}
func (*Const) expr()          {}
func (*JoinedStr) expr()      {}
func (*FormattedValue) expr() {}
func (*BinOp) expr()          {}
func (*UnaryOp) expr()        {}
func (*BoolOp) expr()         {}
func (*Compare) expr()        {}
func (*Call) expr()           {}
func (*Attribute) expr()      {}
func (*Subscript) expr()      {}
func (*Slice) expr()          {}
func (*List) expr()           {}
func (*Tuple) expr()          {}
func (*Set) expr()            {}
func (*Dict) expr()           {}
func (*Comp) expr()           {}
func (*Lambda) expr()         {}
func (*IfExp) expr()          {}
func (*NamedExpr) expr()      {}
func (*Starred) expr()        {}
func (*Yield) expr()          {}

func (*ExprStmt) stmt()    {}
func (*Assign) stmt()      {}
func (*AugAssign) stmt()   {}
func (*AnnAssign) stmt()   {}
func (*Return) stmt()      {}
func (*Raise) stmt()       {}
func (*Del) stmt()         {}
func (*Pass) stmt()        {}
func (*Break) stmt()       {}
func (*Continue) stmt()    {}
func (*Global) stmt()      {}
func (*Nonlocal) stmt()    {}
func (*Import) stmt()      {}
func (*ImportFrom) stmt()  {}
func (*If) stmt()          {}
func (*While) stmt()       {}
func (*For) stmt()         {}
func (*Try) stmt()         {}
func (*With) stmt()        {}
func (*FunctionDef) stmt() {}
func (*ClassDef) stmt()    {}
func (*Assert) stmt()      {}
func (*Match) stmt()       {}
func (*TypeAlias) stmt()   {}

// Module is a parsed file.
type Module struct {
	File string
	Body []Stmt
	// Ignore holds lines carrying a "# type: ignore" or "# noqa" comment.
	Ignore map[int32]bool
	// Escapes are the positions of texts in triple quotes that contain both
	// real line breaks and the escape \n.
	Escapes []Pos
}

// Op is an operator. The values are part of the bytecode format.
type Op uint8

const (
	Add Op = iota
	Sub
	Mul
	Div
	FloorDiv
	Mod
	Pow
	LShift
	RShift
	BitAnd
	BitOr
	BitXor
	MatMul
	Eq
	Ne
	Lt
	Le
	Gt
	Ge
	In
	NotIn
	Is
	IsNot
	Neg
	UPos
	Invert
	Not
)

var opNames = [...]string{"+", "-", "*", "/", "//", "%", "**", "<<", ">>", "&", "|", "^", "@",
	"==", "!=", "<", "<=", ">", ">=", "in", "not in", "is", "is not", "-", "+", "~", "not"}

func (o Op) String() string { return opNames[o] }
