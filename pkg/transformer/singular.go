package transformer

import "strings"

// singularWords are words that end in "s" without being a plural: words of
// Latin or Greek origin, names and acronyms common in APIs, and words with one
// form for both numbers. A plural that adds "es" to one of them ("statuses",
// "lenses") is recognized too.
var singularWords = wordSet(`
	alias analytics apache atlas aws bias canvas chaos cms cors cosmos css dns
	ecs efs eks ethos faas gas gis gps https iaas ics iis ios jenkins kms
	kubernetes lens logistics macos means mms nas news nfs paas pancreas
	postgres rds redis rss saas sas series sms sns species sqs tls tms vps`)

// usPlurals are the plurals of words that end in "u". Every other word that
// ends in "us" is taken to be singular (status, bonus, campus, ...).
var usPlurals = wordSet(`
	bayous cpus dpus emus gnus gpus gurus haikus menus mpus npus skus submenus
	tofus tpus tutus vcpus vgpus vpus`)

// irregularPlurals maps plurals to singulars that the rules below cannot
// derive from the spelling, usually because two classes of words share an
// ending ("leaves" and "archives", "heroes" and "shoes", "caches" and
// "branches").
var irregularPlurals = map[string]string{
	// -f and -fe
	"bookshelves": "bookshelf", "calves": "calf", "elves": "elf", "halves": "half",
	"hooves": "hoof", "knives": "knife", "leaves": "leaf", "lives": "life",
	"loaves": "loaf", "scarves": "scarf", "selves": "self", "sheaves": "sheaf",
	"shelves": "shelf", "thieves": "thief", "wharves": "wharf", "wives": "wife",
	"wolves": "wolf",
	// -ix and -ex
	"apices": "apex", "appendices": "appendix", "codices": "codex",
	"cortices": "cortex", "indices": "index", "matrices": "matrix",
	"subindices": "subindex", "vertices": "vertex", "vortices": "vortex",
	// -is
	"axes": "axis", "bases": "base", "crises": "crisis", "diagnoses": "diagnosis",
	"ellipses": "ellipsis", "emphases": "emphasis", "hypotheses": "hypothesis",
	"oases": "oasis", "parentheses": "parenthesis", "prognoses": "prognosis",
	"synopses": "synopsis", "syntheses": "synthesis", "theses": "thesis",
	// doubled consonants
	"quizzes": "quiz", "whizzes": "whiz", "gasses": "gas", "busses": "bus",
}

// eFinalPlurals are plurals whose singular keeps the "e", although their
// ending usually takes a plural "es" ("cache", "shoe") or "ies" ("movie").
var eFinalPlurals = wordSet(`
	aches avalanches brioches caches cliches creches douches headaches
	microfiches niches pastiches psyches quiches toothaches
	aloes canoes floes foes hoes horseshoes oboes roes shoes snowshoes toes woes
	birdies brownies calories collies cookies doggies foodies freebies genies
	goalies hippies hoodies lies magpies menageries movies newbies pies pixies
	prairies rookies selfies smoothies sorties talkies ties veggies zombies
	abuses excuses fuses muses reuses ruses impasses mousses finesses`)

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(words) {
		set[w] = true
	}
	return set
}

// singularize returns the singular of a lower-case snake_case name by turning
// its last word into the singular ("alert_policies" -> "alert_policy").
func singularize(s string) string {
	head, word := "", s
	if i := strings.LastIndexByte(s, '_'); i >= 0 {
		head, word = s[:i+1], s[i+1:]
	}
	return head + singularWord(word)
}

// SingularName returns the snake_case name that a path segment gives the
// objects below it: "alert-policies" names an "alert_policy".
func SingularName(segment string) string {
	return singularize(ToSnakeCase(segment))
}

func singularWord(w string) string {
	if irregular, ok := irregularPlurals[w]; ok {
		return irregular
	}
	if len(w) < 3 || !strings.HasSuffix(w, "s") || isSingularWord(w) {
		return w
	}
	if eFinalPlurals[w] {
		return w[:len(w)-1]
	}
	if stem, ok := strings.CutSuffix(w, "es"); ok {
		// A stem in "aus" or "ous" is cut from "clause" or "warehouse".
		if isSingularWord(stem) && !strings.HasSuffix(stem, "aus") && !strings.HasSuffix(stem, "ous") {
			return stem
		}
		if len(w) > 4 && addsES(w, stem) {
			return stem
		}
		if stem, ok := strings.CutSuffix(w, "yses"); ok {
			return stem + "ysis"
		}
		if stem, ok := strings.CutSuffix(w, "ies"); ok && stem != "" && !isVowel(stem[len(stem)-1]) {
			return stem + "y"
		}
	}
	return w[:len(w)-1]
}

// isSingularWord reports whether w is a singular that ends in "s".
func isSingularWord(w string) bool {
	switch {
	case singularWords[w]:
		return true
	case strings.HasSuffix(w, "ss"), strings.HasSuffix(w, "sis"), w == "axis":
		return true
	case strings.HasSuffix(w, "us"):
		return len(w) > 2 && !usPlurals[w]
	}
	return false
}

// addsES reports whether the plural w is its singular, stem, plus "es": after
// a sibilant (box, church, dish) and after a consonant and "o" (hero).
func addsES(w, stem string) bool {
	for _, ending := range []string{"ches", "shes", "xes"} {
		if strings.HasSuffix(w, ending) {
			return true
		}
	}
	return strings.HasSuffix(stem, "o") && len(stem) > 2 && !isVowel(stem[len(stem)-2])
}

func isVowel(b byte) bool {
	switch b {
	case 'a', 'e', 'i', 'o', 'u':
		return true
	}
	return false
}
