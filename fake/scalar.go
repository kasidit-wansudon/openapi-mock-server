package fake

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

func rat(v any) *big.Rat {
	if r, ok := new(big.Rat).SetString(fmt.Sprint(v)); ok {
		return r
	}
	return new(big.Rat)
}

// usual are ranges that look right for common names: lowest, highest, decimals.
var usual = []struct {
	pattern *regexp.Regexp
	low, up int64
	digits  int
}{
	{regexp.MustCompile(`^(page|current_?page)$`), 1, 1, 0},
	{regexp.MustCompile(`(per_?page|page_?size|limit)$`), 20, 20, 0},
	{regexp.MustCompile(`(price|total|amount|cost|balance|tax)$`), 1, 500, 2},
	{regexp.MustCompile(`(quantity|qty)$`), 1, 9, 0},
	{regexp.MustCompile(`(count|pages|items)$`), 0, 200, 0},
	{regexp.MustCompile(`^age$`), 18, 80, 0},
	{regexp.MustCompile(`year$`), 1990, 2026, 0},
	{regexp.MustCompile(`(rating|score|stars)$`), 1, 5, 1},
	{regexp.MustCompile(`(percent|percentage)$`), 0, 100, 1},
	{regexp.MustCompile(`^lat(itude)?$`), -60, 70, 5},
	{regexp.MustCompile(`^(lng|lon|longitude)$`), -180, 180, 5},
}

// number picks a multiple of a step between the limits, in exact arithmetic:
// 0.1 has to stay a multiple of 0.01.
func (g *Generator) number(s map[string]any, name string, whole bool) (any, error) {
	low, up, digits := int64(1), int64(9999), 2
	for _, u := range usual {
		if u.pattern.MatchString(snake(name)) {
			low, up, digits = u.low, u.up, u.digits
			break
		}
	}
	if whole {
		digits = 0
	}
	step := new(big.Rat).SetFrac(big.NewInt(1), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil))
	if s["multipleOf"] != nil {
		if m := rat(s["multipleOf"]); m.Sign() > 0 {
			step = m
			if whole && !m.IsInt() {
				step = new(big.Rat).SetInt(m.Num()) // the multiples of 3/2 that are whole numbers
			}
		}
	}
	from, hasFrom, openFrom := bound(s, "minimum", "exclusiveMinimum", 1)
	to, hasTo, openTo := bound(s, "maximum", "exclusiveMaximum", -1)
	if hasFrom && hasTo && (from.Cmp(to) > 0 || from.Cmp(to) == 0 && (openFrom || openTo)) {
		return nil, errNoNumber
	}
	width := new(big.Rat).Mul(step, big.NewRat(100, 1))
	inside := func(r *big.Rat) bool { return (!hasFrom || r.Cmp(from) >= 0) && (!hasTo || r.Cmp(to) <= 0) }
	a, b := new(big.Rat).SetInt64(low), new(big.Rat).SetInt64(up)
	for range 2 {
		if !inside(a) || !inside(b) { // the usual range does not apply: use the limits
			switch {
			case hasFrom && hasTo:
				a, b = from, to
			case hasFrom:
				a, b = from, new(big.Rat).Add(from, width)
			case hasTo:
				a, b = new(big.Rat).Sub(to, width), to
			}
		}
		first := roundUp(new(big.Rat).Quo(a, step))
		last := new(big.Int).Neg(roundUp(new(big.Rat).Neg(new(big.Rat).Quo(b, step))))
		one := big.NewInt(1)
		if openFrom && times(first, step).Cmp(from) == 0 {
			first.Add(first, one)
		}
		if openTo && times(last, step).Cmp(to) == 0 {
			last.Sub(last, one)
		}
		if first.Cmp(last) <= 0 {
			span := new(big.Int).Sub(last, first)
			k := new(big.Int).SetUint64(g.rnd.Uint64())
			k.Mod(k, span.Add(span, one)).Add(k, first)
			return decimal(times(k, step)), nil
		}
		// No multiple of the step in the usual range: try everything allowed.
		if a, b = from, to; !hasTo {
			b = new(big.Rat).Add(a, width)
		}
	}
	if s["multipleOf"] == nil && !whole { // the limits are closer together than one step
		mid := new(big.Rat).Add(a, b)
		return decimal(mid.Quo(mid, big.NewRat(2, 1))), nil
	}
	return nil, errNoNumber
}

var errNoNumber = errors.New("no number fits between the limits")

// bound joins the inclusive and the exclusive limit. sign is 1 for a lower limit.
func bound(s map[string]any, inclusive, exclusive string, sign int) (limit *big.Rat, ok, open bool) {
	limit = new(big.Rat)
	if s[inclusive] != nil {
		limit, ok = rat(s[inclusive]), true
	}
	if s[exclusive] != nil {
		if e := rat(s[exclusive]); !ok || e.Cmp(limit)*sign >= 0 {
			return e, true, true
		}
	}
	return limit, ok, false
}

func times(k *big.Int, step *big.Rat) *big.Rat {
	return new(big.Rat).Mul(new(big.Rat).SetInt(k), step)
}

func roundUp(r *big.Rat) *big.Int {
	q, m := new(big.Int).DivMod(r.Num(), r.Denom(), new(big.Int))
	if m.Sign() != 0 {
		q.Add(q, big.NewInt(1))
	}
	return q
}

func decimal(r *big.Rat) json.Number {
	if r.IsInt() {
		return json.Number(r.Num().String())
	}
	digits, exact := r.FloatPrec()
	if !exact {
		digits = 15
	}
	return json.Number(r.FloatString(digits))
}

// text makes a string. A pattern beats the format, the format beats the name.
func (g *Generator) text(s map[string]any, name string) (any, error) {
	least, _ := limit(s, "minLength")
	most, limited := limit(s, "maxLength")
	if !limited {
		most = 1 << 30
	}
	if least > most || least > 1_000_000 {
		return nil, fmt.Errorf("no string has %d to %d characters", least, most)
	}
	if pattern, ok := s["pattern"].(string); ok {
		return g.matching(pattern, least, most)
	}
	format, _ := s["format"].(string)
	if v, ok := g.formatted(format); ok {
		return v, nil
	}
	v := g.named(snake(name))
	for utf8.RuneCountInString(v) < least {
		v += " " + g.pick(words)
	}
	if runes := []rune(v); len(runes) > most {
		v = string(runes[:most])
	}
	return v, nil
}

func (g *Generator) pick(list []string) string { return list[g.rnd.IntN(len(list))] }

func (g *Generator) digits(n int) string {
	var b strings.Builder
	for range n {
		b.WriteByte(byte('0' + g.rnd.IntN(10)))
	}
	return b.String()
}

// day is a moment in 2026. A fixed year keeps values the same from run to run.
func (g *Generator) day() time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(g.rnd.IntN(365*24*3600)) * time.Second)
}

func (g *Generator) formatted(format string) (string, bool) {
	switch format {
	case "date-time":
		return g.day().Format(time.RFC3339), true
	case "date":
		return g.day().Format(time.DateOnly), true
	case "time":
		return g.day().Format("15:04:05Z"), true
	case "duration":
		return fmt.Sprintf("PT%dM", 1+g.rnd.IntN(90)), true
	case "email", "idn-email":
		return strings.ToLower(g.pick(firstNames)+"."+g.pick(lastNames)) + "@example.com", true
	case "uuid":
		a, b := g.rnd.Uint64(), g.rnd.Uint64()
		return fmt.Sprintf("%08x-%04x-4%03x-%x%03x-%012x", a>>32, a>>16&0xffff, a&0xfff, 8+b>>62, b>>48&0xfff, b&0xffffffffffff), true
	case "uri", "url", "iri":
		return "https://example.com/" + g.pick(words) + "/" + g.digits(4), true
	case "uri-reference", "iri-reference":
		return "/" + g.pick(words) + "/" + g.digits(4), true
	case "hostname", "idn-hostname":
		return g.pick(words) + ".example.com", true
	case "ipv4": // 192.0.2.0/24 and 2001:db8::/32 are reserved for documentation
		return fmt.Sprintf("192.0.2.%d", 1+g.rnd.IntN(254)), true
	case "ipv6":
		return fmt.Sprintf("2001:db8::%x", 1+g.rnd.IntN(0xfffe)), true
	case "byte":
		return "bW9jayBkYXRh", true
	case "json-pointer":
		return "/" + g.pick(words), true
	}
	return "", false
}

// named guesses from the property name what a string should look like.
func (g *Generator) named(name string) string {
	ends := func(suffixes ...string) bool {
		for _, s := range suffixes {
			if name == s || strings.HasSuffix(name, "_"+s) {
				return true
			}
		}
		return false
	}
	format := ""
	switch {
	case ends("email"):
		format = "email"
	case ends("url", "uri", "link", "website", "avatar", "image"):
		format = "uri"
	case ends("at", "timestamp"):
		format = "date-time"
	case ends("date", "birthday"):
		format = "date"
	case ends("uuid", "guid"):
		format = "uuid"
	case ends("ip", "ip_address"):
		format = "ipv4"
	case ends("host", "hostname", "domain"):
		format = "hostname"
	case ends("first_name", "given_name"):
		return g.pick(firstNames)
	case ends("last_name", "family_name", "surname"):
		return g.pick(lastNames)
	case ends("name", "author", "owner", "customer", "user") && !ends("file_name", "product_name", "company_name"):
		return g.pick(firstNames) + " " + g.pick(lastNames)
	case ends("company", "company_name", "organization"):
		return title(g.pick(words)) + " " + g.pick([]string{"Ltd", "Inc", "GmbH", "Co"})
	case ends("phone", "mobile", "phone_number"):
		return "+1-202-555-01" + g.digits(2) // reserved for fiction
	case ends("city"):
		return g.pick([]string{"Bangkok", "Lisbon", "Toronto", "Nairobi", "Osaka", "Mexico City"})
	case ends("country"):
		return g.pick([]string{"Thailand", "Portugal", "Canada", "Kenya", "Japan", "Mexico"})
	case ends("currency"):
		return g.pick([]string{"THB", "EUR", "CAD", "KES", "JPY", "MXN"})
	case ends("address", "street"):
		return g.digits(2) + " " + title(g.pick(words)) + " Street"
	case ends("zip", "postcode", "postal_code", "zip_code"):
		return g.digits(5)
	case ends("id", "number", "no", "code", "sku"):
		return strings.ToUpper(g.pick(words)[:3]) + "-" + g.digits(4)
	case ends("token", "key", "secret", "password"):
		return "mock-" + g.digits(12)
	case ends("title", "subject", "product_name"):
		return title(g.pick(words)) + " " + g.pick(words)
	case ends("description", "text", "body", "content", "message", "comment", "note", "notes", "summary"):
		text := title(g.pick(words))
		for range 5 {
			text += " " + g.pick(words)
		}
		return text + "."
	default:
		return g.pick(words)
	}
	v, _ := g.formatted(format)
	return v
}

func title(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

var humps = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func snake(name string) string {
	return strings.ToLower(strings.ReplaceAll(humps.ReplaceAllString(name, "${1}_$2"), "-", "_"))
}

var (
	firstNames = strings.Fields("Ada Boon Carla Dao Emil Fatima Gita Hugo Ines Jonas Kanya Lena Malee Nadia Omar Priya Rafael Somchai Tara Yuki")
	lastNames  = strings.Fields("Andersen Baker Chaiyasit Diaz Eriksen Fischer Garcia Haddad Ito Jansen Kovac Lopez Moreau Nakamura Okafor Patel Rossi Silva Tanaka Weber")
	words      = strings.Fields("amber basil cedar delta ember fjord garnet harbor indigo jasmine kelp lotus maple nectar olive pepper quartz river saffron timber umber velvet willow yarrow zephyr")
)
