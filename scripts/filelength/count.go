package main

import (
	"bytes"
	"go/scanner"
	"go/token"
	"path"
	"strings"
)

// language picks the comment and string syntax a file is counted with.
type language int

const (
	langGo language = iota
	langTS
	langSQL
)

// languageOf maps a file name to its counting rules. ok is false for a file
// the guard does not measure.
func languageOf(name string) (lang language, ok bool) {
	switch path.Ext(name) {
	case ".go":
		return langGo, true
	case ".ts", ".tsx":
		if strings.HasSuffix(name, ".d.ts") {
			return 0, false
		}
		return langTS, true
	case ".sql":
		return langSQL, true
	}
	return 0, false
}

// countCodeLines returns the number of lines that carry code: not blank and
// not wholly a comment. A line with code and a trailing comment counts, so
// does every line of a multi-line string (a raw SQL query in a Go file is
// code, however much it looks like a comment).
func countCodeLines(lang language, src []byte) int {
	if lang == langGo {
		return countGo(src)
	}
	return countWalk(lang, src)
}

// countGo uses the real Go scanner, so comments, raw strings and rune
// literals are classified exactly.
func countGo(src []byte) int {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var s scanner.Scanner
	// A file that does not parse still gets counted from the tokens the
	// scanner could read: the guard must not turn a syntax error into a pass.
	s.Init(file, src, func(token.Position, string) {}, 0)
	lines := map[int]struct{}{}
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.SEMICOLON && lit == "\n" {
			// The automatic semicolon sits at the end of a line that already
			// has a token on it (or after a comment); it is not code itself.
			continue
		}
		start := fset.Position(pos).Line
		end := start
		if tok == token.STRING || tok == token.CHAR {
			end = start + bytes.Count([]byte(lit), []byte("\n"))
		}
		for l := start; l <= end; l++ {
			lines[l] = struct{}{}
		}
	}
	return len(lines)
}

// countWalk is a small character state machine for TypeScript and SQL. It
// tracks line and block comments and string literals, so a "//" inside a
// string or URL is not a comment and a "/*" inside a glob string does not
// open a block comment that swallows the rest of the file.
func countWalk(lang language, src []byte) int {
	var (
		count     int
		hasCode   bool
		inBlock   bool
		inLine    bool
		quote     byte // ' or " (one line) or ` (may span lines); 0 when outside a string
		backslash bool
	)
	endLine := func() {
		if hasCode {
			count++
		}
		hasCode = false
		inLine = false
		if quote == '\'' || quote == '"' {
			// An ordinary string cannot span lines, so an unterminated one is
			// a regex literal or a stray quote the walker misread. Resetting
			// keeps one such line from corrupting the rest of the file.
			quote = 0
		}
		backslash = false
	}
	for i := 0; i < len(src); i++ {
		c := src[i]
		if c == '\n' {
			endLine()
			continue
		}
		if inLine {
			continue
		}
		if inBlock {
			if c == '*' && i+1 < len(src) && src[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		}
		if quote != 0 {
			hasCode = true
			if backslash {
				backslash = false
				continue
			}
			if c == '\\' && lang == langTS {
				backslash = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch {
		case c == ' ' || c == '\t' || c == '\r':
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			inBlock = true
			i++
		case lang == langTS && c == '/' && i+1 < len(src) && src[i+1] == '/':
			inLine = true
		case lang == langSQL && c == '-' && i+1 < len(src) && src[i+1] == '-':
			inLine = true
		case c == '\'' || c == '"' || (lang == langTS && c == '`'):
			quote = c
			hasCode = true
		default:
			hasCode = true
		}
	}
	if hasCode {
		count++
	}
	return count
}
