package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const branchCountDirEnv = "JIG_BRANCHCOVER_DIR"

type goPackage struct {
	ImportPath   string   `json:"ImportPath"`
	Dir          string   `json:"Dir"`
	Name         string   `json:"Name"`
	GoFiles      []string `json:"GoFiles"`
	CgoFiles     []string `json:"CgoFiles"`
	TestGoFiles  []string `json:"TestGoFiles"`
	XTestGoFiles []string `json:"XTestGoFiles"`
	Imports      []string `json:"Imports"`
	TestImports  []string `json:"TestImports"`
	XTestImports []string `json:"XTestImports"`
}

type branch struct {
	ID          int
	Package     string
	File        string
	Line        int
	Construct   string
	Outcome     string
	Unsupported string
}

type helperNameSet struct {
	key        string
	hit        string
	count      string
	privateOut string
	publicOut  string
	sourceFile string
	testFile   string
}

type sourceEdit struct {
	start int
	end   int
	text  string
}

func helperNames(importPath string) helperNameSet {
	sum := sha256.Sum256([]byte(importPath))
	key := hex.EncodeToString(sum[:6])
	return helperNameSet{
		key:        key,
		hit:        "_jigBranchcoverHit_" + key,
		count:      "_jigBranchcoverCounts_" + key,
		privateOut: "_jigBranchcoverFlush_" + key,
		publicOut:  "BranchcoverFlush_" + key,
		sourceFile: "zz_branchcover_generated_" + key + ".go",
		testFile:   "zz_branchcover_main_" + key + "_test.go",
	}
}

func instrumentFile(root string, pkg goPackage, file string, startID int, names helperNameSet) ([]branch, []byte, error) {
	path := filepath.Join(pkg.Dir, file)
	source, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, path, source, parser.ParseComments|parser.AllErrors)
	if err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", path, err)
	}
	instrumenter := branchInstrumenter{
		file:     filepath.ToSlash(filepath.Join(filepath.Base(pkg.Dir), file)),
		fset:     fset,
		fileNode: fset.File(parsed.Pos()),
		source:   source,
		names:    names,
		nextID:   startID,
	}
	if rel, err := filepath.Rel(root, path); err == nil {
		instrumenter.file = filepath.ToSlash(rel)
	}
	instrumenter.instrument(parsed)
	transformed, err := instrumenter.apply()
	if err != nil {
		return nil, nil, fmt.Errorf("instrument %s: %w", path, err)
	}
	return instrumenter.branches, transformed, nil
}

func enumerateBranches(root string, pkg goPackage, file string) ([]branch, error) {
	branches, _, err := instrumentFile(root, pkg, file, 0, helperNames(pkg.ImportPath))
	return branches, err
}

type branchInstrumenter struct {
	file             string
	fset             *token.FileSet
	fileNode         *token.File
	source           []byte
	names            helperNameSet
	nextID           int
	branches         []branch
	edits            []sourceEdit
	flags            map[ast.Node][]string
	fallthroughFlags map[ast.Node]string
}

func (in *branchInstrumenter) instrument(file *ast.File) {
	in.flags = make(map[ast.Node][]string)
	in.fallthroughFlags = make(map[ast.Node]string)
	in.instrumentFunction(file)
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.IfStmt:
			in.instrumentIf(n)
		case *ast.SwitchStmt:
			in.instrumentSwitch(n, "switch")
		case *ast.TypeSwitchStmt:
			in.instrumentTypeSwitch(n)
		case *ast.SelectStmt:
			in.instrumentSelect(n)
		}
		return true
	})
	for fn, flags := range in.flags {
		body := fn.(*ast.BlockStmt)
		sort.Strings(flags)
		var declarations strings.Builder
		for _, name := range flags {
			fmt.Fprintf(&declarations, "\nvar %s bool", name)
		}
		in.insert(afterOpenBrace(in.fset, body), declarations.String()+"\n")
	}
}

func (in *branchInstrumenter) instrumentFunction(file *ast.File) {
	var walk func(ast.Node)
	walk = func(node ast.Node) {
		switch fn := node.(type) {
		case *ast.FuncDecl:
			walk(fn.Body)
			return
		case *ast.FuncLit:
			walk(fn.Body)
			return
		}
		body, ok := node.(*ast.BlockStmt)
		if !ok {
			return
		}
		ast.Inspect(body, func(child ast.Node) bool {
			if child != body {
				switch nested := child.(type) {
				case *ast.FuncLit:
					walk(nested)
					return false
				case *ast.SwitchStmt:
					in.prepareFallthroughFlag(nested, body)
				case *ast.TypeSwitchStmt:
					in.prepareFallthroughFlag(nested, body)
				}
			}
			return true
		})
	}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok {
			walk(fn)
		}
	}
}

func (in *branchInstrumenter) prepareFallthroughFlag(node ast.Node, body *ast.BlockStmt) {
	var clauses []*ast.CaseClause
	switch n := node.(type) {
	case *ast.SwitchStmt:
		for _, stmt := range n.Body.List {
			if clause, ok := stmt.(*ast.CaseClause); ok {
				clauses = append(clauses, clause)
			}
		}
	case *ast.TypeSwitchStmt:
		for _, stmt := range n.Body.List {
			if clause, ok := stmt.(*ast.CaseClause); ok {
				clauses = append(clauses, clause)
			}
		}
	}
	var fallthroughs []*ast.BranchStmt
	for _, clause := range clauses {
		for _, stmt := range clause.Body {
			if branchStmt, ok := stmt.(*ast.BranchStmt); ok && branchStmt.Tok == token.FALLTHROUGH {
				fallthroughs = append(fallthroughs, branchStmt)
			}
		}
	}
	if len(fallthroughs) == 0 {
		return
	}
	flagName := fmt.Sprintf("_jigBranchcoverFallthrough_%s_%d", in.names.key, in.fset.Position(node.Pos()).Offset)
	for {
		if existing := in.flags[body]; !contains(existing, flagName) {
			break
		}
		flagName += "x"
	}
	in.flags[body] = append(in.flags[body], flagName)
	for _, stmt := range fallthroughs {
		in.insert(in.offset(stmt.Pos()), flagName+" = true; ")
	}
	in.fallthroughFlags[node] = flagName
}

func (in *branchInstrumenter) instrumentIf(stmt *ast.IfStmt) {
	line := in.fset.Position(stmt.If).Line
	trueID := in.addBranch(line, "if", "true")
	in.insert(afterOpenBrace(in.fset, stmt.Body), fmt.Sprintf("\n%s(%d)\n", in.names.hit, trueID))
	falseID := in.addBranch(line, "if", "false")
	switch other := stmt.Else.(type) {
	case *ast.BlockStmt:
		in.insert(afterOpenBrace(in.fset, other), fmt.Sprintf("\n%s(%d)\n", in.names.hit, falseID))
	case *ast.IfStmt:
		elsePos, ok := in.findKeyword(stmt.Body.End(), other.Pos(), token.ELSE)
		if !ok {
			return
		}
		end := in.offset(other.End())
		in.insert(elsePos, fmt.Sprintf(" { %s(%d); ", in.names.hit, falseID))
		in.insert(end, " }")
	default:
		in.insert(in.offset(stmt.Body.End()), fmt.Sprintf(" else { %s(%d) }", in.names.hit, falseID))
	}
}

func (in *branchInstrumenter) instrumentSwitch(stmt *ast.SwitchStmt, construct string) {
	in.instrumentCaseList(stmt.Body.List, stmt.Body.Rbrace, construct, in.fallthroughFlags[stmt])
}

func (in *branchInstrumenter) instrumentTypeSwitch(stmt *ast.TypeSwitchStmt) {
	in.instrumentCaseList(stmt.Body.List, stmt.Body.Rbrace, "type switch", in.fallthroughFlags[stmt])
}

func (in *branchInstrumenter) instrumentCaseList(stmts []ast.Stmt, close token.Pos, construct, fallthroughFlag string) {
	hasDefault := false
	for _, stmt := range stmts {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		outcome := caseOutcome(in.source, in.fset, clause)
		if outcome == "default" {
			hasDefault = true
		}
		id := in.addBranch(in.fset.Position(clause.Case).Line, construct, outcome)
		if fallthroughFlag != "" {
			in.insert(in.offset(clause.Colon)+1, fmt.Sprintf("\nif %s { %s = false } else { %s(%d) }\n", fallthroughFlag, fallthroughFlag, in.names.hit, id))
		} else {
			in.insert(in.offset(clause.Colon)+1, fmt.Sprintf("\n%s(%d)\n", in.names.hit, id))
		}
	}
	if !hasDefault {
		line := in.fset.Position(close).Line
		id := in.addBranch(line, construct, "no matching case")
		in.insert(in.offset(close), fmt.Sprintf("\ndefault: %s(%d)\n", in.names.hit, id))
	}
}

func (in *branchInstrumenter) instrumentSelect(stmt *ast.SelectStmt) {
	for _, item := range stmt.Body.List {
		clause, ok := item.(*ast.CommClause)
		if !ok {
			continue
		}
		outcome := "default"
		if clause.Comm != nil {
			outcome = "case " + sourceText(in.source, in.fset, clause.Comm)
		}
		id := in.addBranch(in.fset.Position(clause.Case).Line, "select", outcome)
		in.insert(in.offset(clause.Colon)+1, fmt.Sprintf("\n%s(%d)\n", in.names.hit, id))
	}
}

func (in *branchInstrumenter) addBranch(line int, construct, outcome string) int {
	id := in.nextID
	in.nextID++
	in.branches = append(in.branches, branch{ID: id, File: in.file, Line: line, Construct: construct, Outcome: outcome})
	return id
}

func (in *branchInstrumenter) insert(offset int, text string) {
	in.edits = append(in.edits, sourceEdit{start: offset, end: offset, text: text})
}

func (in *branchInstrumenter) findKeyword(start, end token.Pos, wanted token.Token) (int, bool) {
	startOffset, endOffset := in.offset(start), in.offset(end)
	file := in.fset.File(start)
	if file == nil {
		return 0, false
	}
	var scan scanner.Scanner
	scan.Init(file, in.source, nil, scanner.ScanComments)
	for {
		pos, tok, _ := scan.Scan()
		if tok == token.EOF {
			return 0, false
		}
		offset := file.Offset(pos)
		if offset < startOffset {
			continue
		}
		if offset >= endOffset {
			return 0, false
		}
		if tok == wanted {
			return offset + len(tok.String()), true
		}
	}
}

func (in *branchInstrumenter) offset(pos token.Pos) int {
	if in.fileNode == nil {
		return 0
	}
	return in.fileNode.Offset(pos)
}

func (in *branchInstrumenter) apply() ([]byte, error) {
	if len(in.edits) == 0 {
		return in.source, nil
	}
	sort.SliceStable(in.edits, func(i, j int) bool {
		if in.edits[i].start != in.edits[j].start {
			return in.edits[i].start > in.edits[j].start
		}
		return in.edits[i].end > in.edits[j].end
	})
	output := append([]byte(nil), in.source...)
	lastStart := len(output) + 1
	for _, edit := range in.edits {
		if edit.start < 0 || edit.end < edit.start || edit.end > len(output) || edit.end > lastStart {
			return nil, fmt.Errorf("overlapping or invalid source edit at byte %d", edit.start)
		}
		output = append(output[:edit.start], append([]byte(edit.text), output[edit.end:]...)...)
		lastStart = edit.start
	}
	formatted, err := formatGoSource(output)
	if err != nil {
		return nil, fmt.Errorf("format generated source: %w", err)
	}
	return formatted, nil
}

func afterOpenBrace(fset *token.FileSet, block *ast.BlockStmt) int {
	file := fset.File(block.Lbrace)
	return file.Offset(block.Lbrace) + 1
}

func caseOutcome(source []byte, fset *token.FileSet, clause *ast.CaseClause) string {
	if clause.List == nil {
		return "default"
	}
	parts := make([]string, 0, len(clause.List))
	for _, expr := range clause.List {
		parts = append(parts, sourceText(source, fset, expr))
	}
	return "case " + strings.Join(parts, ", ")
}

func sourceText(source []byte, fset *token.FileSet, node ast.Node) string {
	file := fset.File(node.Pos())
	if file == nil {
		return "?"
	}
	start, end := file.Offset(node.Pos()), file.Offset(node.End())
	if start < 0 || end < start || end > len(source) {
		return "?"
	}
	return strings.Join(strings.Fields(string(source[start:end])), " ")
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func generatedHelper(packageName string, count int, names helperNameSet) []byte {
	return []byte(fmt.Sprintf(`package %s

import (
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
)

var %s [%d]uint64

func %s(id int) {
	atomic.AddUint64(&%s[id], 1)
}

func %s(key string) error {
	dir := os.Getenv(%q)
	if dir == "" {
		return nil
	}
	data := make([]byte, 0, %d*8)
	for id := 0; id < len(%s); id++ {
		data = strconv.AppendInt(data, int64(id), 10)
		data = append(data, ' ')
		data = strconv.AppendUint(data, atomic.LoadUint64(&%s[id]), 10)
		data = append(data, '\n')
	}
	return os.WriteFile(filepath.Join(dir, %q+"-"+key+".txt"), data, 0o600)
}

func %s(key string) error {
	return %s(key)
}
`, packageName, names.count, count, names.hit, names.count, names.privateOut, branchCountDirEnv, count*12, names.count, names.count, names.key, names.publicOut, names.privateOut))
}

func generatedTestMain(testPkg goPackage, targets []goPackage, self bool) []byte {
	names := helperNames(testPkg.ImportPath)
	var source strings.Builder
	fmt.Fprintf(&source, "package %s\n\n", testPkg.Name)
	source.WriteString("import (\n\t\"fmt\"\n\t\"os\"\n\t\"testing\"\n")
	aliases := make(map[string]string, len(targets))
	for i, target := range targets {
		alias := fmt.Sprintf("_branchcover%d", i)
		aliases[target.ImportPath] = alias
		fmt.Fprintf(&source, "\t%s %q\n", alias, target.ImportPath)
	}
	source.WriteString(")\n\nfunc TestMain(m *testing.M) {\n\tcode := m.Run()\n")
	if self {
		// The target package is deliberately omitted from imports to avoid an
		// import cycle with its own generated TestMain.
		fmt.Fprintf(&source, "\tif err := %s(\"%s\"); err != nil { fmt.Fprintln(os.Stderr, err); code = 1 }\n", names.privateOut, names.key)
	}
	for _, target := range targets {
		targetNames := helperNames(target.ImportPath)
		fmt.Fprintf(&source, "\tif err := %s.%s(\"%s\"); err != nil { fmt.Fprintln(os.Stderr, err); code = 1 }\n", aliases[target.ImportPath], targetNames.publicOut, names.key)
	}
	source.WriteString("\tos.Exit(code)\n}\n")
	formatted, err := formatGoSource([]byte(source.String()))
	if err != nil {
		return []byte(source.String())
	}
	return formatted
}

func formatGoSource(source []byte) ([]byte, error) {
	cmd := exec.Command("gofmt")
	cmd.Stdin = bytes.NewReader(source)
	var output, stderr bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("gofmt: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return output.Bytes(), nil
}
