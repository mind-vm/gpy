// Package compile turns syntax trees into bytecode.
package compile

// Tuple is a constant tuple.
type Tuple []any

// Kind describes what a code object is used for.
type Kind uint8

const (
	KindFunction Kind = iota
	KindGenerator
	KindClass
	KindModule
)

// ExcEntry maps an instruction range to its exception handler.
type ExcEntry struct{ Start, End, Target, Depth int32 }

// Handled is an instruction range in which the exception stored in a local
// slot is being handled. New exceptions get it as their context.
type Handled struct{ Start, End, Slot int32 }

// Code is an immutable compiled code block.
type Code struct {
	Name, Qual, File string
	Doc              string
	HasDoc           bool
	Kind             Kind
	Line             int32
	Ins              []uint32 // opcode in the low 8 bits, argument above
	Lines            []int32
	Cols             []int32 // in bytes, from 1
	Consts           []any   // nil, bool, int64, *big.Int, float64, string, []byte, syntax.Ellipsis, Tuple, *Code
	Names            []string
	LocalNames       []string // "" for temporaries
	// Parameters occupy the first local slots in this order:
	// positional, keyword-only, *args, **kwargs.
	NPos, NPosOnly, NKwOnly int
	VarArgs, KwArgs         bool
	NDefaults               int
	KwDefaults              bool
	Cells                   []int32 // local slots that live in cells
	FreeNames               []string
	FreeSrc                 []int32 // where the parent finds each free variable: slot, or ^freeIndex
	Exc                     []ExcEntry
	Handled                 []Handled
	MaxStack                int
	ClassCell               int32 // slot of __class__ in class bodies, or -1
}

// NLocals is the number of local slots.
func (c *Code) NLocals() int { return len(c.LocalNames) }

// Module is a compiled source file.
type Module struct {
	Name, File string
	Package    bool
	Globals    []string // global slot names
	Places     int      // number of counters, 0 if the module does not count
	Code       *Code
}

// Program is a main module with every local module it can import.
type Program struct {
	Main    *Module
	Modules []*Module
}

// Op is a VM opcode.
type Op uint8

const (
	OpNop Op = iota
	OpPop
	OpDup
	OpDup2
	OpSwap
	OpRot3
	OpPushNull
	OpLoadConst
	OpLoadLocal
	OpLoadLocal2 // a<<12 | b
	OpStoreLocal
	OpDelLocal
	OpClearLocal
	OpLoadCell
	OpStoreCell
	OpDelCell
	OpLoadFree
	OpStoreFree
	OpDelFree
	OpLoadGlobal
	OpStoreGlobal
	OpDelGlobal
	OpLoadName // class namespace; skips the next instruction when found
	OpStoreName
	OpDelName
	OpAnnot
	OpLoadAttr
	OpStoreAttr
	OpDelAttr
	OpLoadMethod
	OpBinary
	OpBinaryConst // const<<8 | op
	OpInplace
	OpUnary
	OpCompare
	OpCompareJF // op<<19 | target
	OpSubscr
	OpStoreSubscr
	OpDelSubscr
	OpBuildSlice
	OpJump
	OpJumpIfFalse
	OpJumpIfTrue
	OpJumpIfFalseOrPop
	OpJumpIfTrueOrPop
	OpGetIter
	OpForIter
	OpBuildList
	OpBuildTuple
	OpBuildSet
	OpBuildDict
	OpListAppend
	OpSetAdd
	OpDictPut
	OpListExtend
	OpSetUpdate
	OpDictUpdate
	OpKwMerge
	OpListToTuple
	OpUnpackSeq
	OpUnpackEx // before<<8 | after
	OpCall
	OpCallKw
	OpCallEx
	OpReturn
	OpYield
	OpYieldFrom
	OpMakeFunction
	OpBuildClass
	OpImport // name<<1 | leaf
	OpImportFrom
	OpImportStar
	OpRaise
	OpReraise
	OpMatchExc
	OpAssertFail
	OpFormat // conv | hasSpec<<8
	OpBuildString
	OpWithEnter
	OpWithExit
	OpWithExc
	OpSuper
	OpMatchSeq
	OpMatchMap
	OpMatchKey
	OpMatchRest
	OpMatchClass
	OpCount // see syntax.Places
	NumOps
)

// MaxCode is the largest number of instructions in one code object.
const MaxCode = 1<<19 - 1

// maxTotal bounds the instructions of a whole module. It keeps nested
// finally blocks, which are inlined, from growing exponentially.
const maxTotal = 1 << 20
