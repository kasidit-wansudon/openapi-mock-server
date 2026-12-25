package fake

import (
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode"
	"unicode/utf8"
)

// matching makes a string for a regular expression by walking its syntax tree.
// The result is checked against the expression, because the walk ignores
// conditions such as \b that do not stand for a character.
func (g *Generator) matching(pattern string, least, most int) (any, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("cannot make a string for pattern %q: Go cannot run it; add an example", pattern)
	}
	tree, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, err
	}
	tree = tree.Simplify()
	for try := range 200 {
		var b strings.Builder
		g.walk(&b, tree, try/4) // longer repetitions if the short ones do not do
		if n := utf8.RuneCountInString(b.String()); n >= least && n <= most && re.MatchString(b.String()) {
			return b.String(), nil
		}
	}
	return nil, fmt.Errorf("found no string for pattern %q with %d to %d characters; add an example", pattern, least, most)
}

func (g *Generator) walk(b *strings.Builder, re *syntax.Regexp, more int) {
	repeat := func(least int) {
		if b.Len() > 1<<16 {
			return
		}
		for range least + g.rnd.IntN(3+more) {
			g.walk(b, re.Sub[0], more)
		}
	}
	switch re.Op {
	case syntax.OpLiteral:
		b.WriteString(string(re.Rune))
	case syntax.OpCharClass:
		b.WriteRune(g.class(re.Rune))
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		b.WriteByte("abcdefghijklmnopqrstuvwxyz -.1"[g.rnd.IntN(30)])
	case syntax.OpStar:
		repeat(0)
	case syntax.OpPlus:
		repeat(1)
	case syntax.OpQuest:
		if g.rnd.IntN(2) == 0 {
			g.walk(b, re.Sub[0], more)
		}
	case syntax.OpCapture, syntax.OpConcat:
		for _, sub := range re.Sub {
			g.walk(b, sub, more)
		}
	case syntax.OpAlternate:
		g.walk(b, re.Sub[g.rnd.IntN(len(re.Sub))], more)
	}
}

// class picks from the letters and digits of a character class, then from its
// other visible ASCII characters, and only then from the rest.
func (g *Generator) class(ranges []rune) rune {
	var plain, visible []rune
	for i := 0; i+1 < len(ranges); i += 2 {
		for r := max(ranges[i], ' '); r <= min(ranges[i+1], '~'); r++ {
			visible = append(visible, r)
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				plain = append(plain, r)
			}
		}
	}
	switch {
	case len(plain) > 0:
		return plain[g.rnd.IntN(len(plain))]
	case len(visible) > 0:
		return visible[g.rnd.IntN(len(visible))]
	case len(ranges) > 0:
		return ranges[0]
	}
	return ' '
}
