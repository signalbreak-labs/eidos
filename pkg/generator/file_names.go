package generator

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
)

// constructKind is the file name prefix of a generated construct's Go files.
type constructKind string

const (
	kindResourceFile   constructKind = "resource"
	kindDataSourceFile constructKind = "data_source"
	kindActionFile     constructKind = "action"
	kindEphemeralFile  constructKind = "ephemeral"
	kindListFile       constructKind = "list"
	kindFunctionFile   constructKind = "function"
)

// Suffixes of the test files generated next to a construct's source file.
const (
	unitTestSuffix       = "_test"
	acceptanceTestSuffix = "_acceptance_test"
	remoteTestSuffix     = "_remote_test"
)

// reservedStemMarker is appended to a construct name whose last word would
// change what its file name means. It is a reserved last word itself, which is
// what keeps the mapping collision-free (see constructFileStem).
const reservedStemMarker = "impl"

// reservedLastWords are the words a construct's file name must not end in:
//
//   - "test" turns the file into a test file, which go build ignores;
//   - "acceptance" and "remote" would give the construct's unit test the name
//     of a sibling construct's acceptance or coverage test;
//   - a GOOS or GOARCH value is an implicit build constraint. The lists mirror
//     the go command's own (internal/syslist), including the ports it only
//     reserves, because the go command excludes files for those too.
var reservedLastWords = wordSet(
	reservedStemMarker, "test", "acceptance", "remote",
	// GOOS
	"aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos",
	"ios", "js", "linux", "nacl", "netbsd", "openbsd", "plan9", "solaris",
	"wasip1", "windows", "zos",
	// GOARCH
	"386", "amd64", "amd64p32", "arm", "armbe", "arm64", "arm64be", "loong64",
	"mips", "mipsle", "mips64", "mips64le", "mips64p32", "mips64p32le", "ppc",
	"ppc64", "ppc64le", "riscv", "riscv64", "s390", "s390x", "sparc",
	"sparc64", "wasm",
)

func wordSet(words ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(words))
	for _, w := range words {
		set[w] = struct{}{}
	}
	return set
}

// constructFileStem returns the part of a construct's Go file names that
// identifies the construct: its snake_case name, with "_impl" appended when the
// name ends in a reserved word. Distinct names keep distinct stems: an
// unmarked stem never ends in "impl", and stripping the marker from a marked
// one gives its name back.
func constructFileStem(name string) string {
	stem := fileName(name)
	last := stem[strings.LastIndexByte(stem, '_')+1:]
	if _, reserved := reservedLastWords[last]; reserved {
		return stem + "_" + reservedStemMarker
	}
	return stem
}

// constructGoPath returns the output path of a construct's generated Go file:
// its source file when suffix is empty, otherwise the test file named by one of
// the *TestSuffix constants. Every writer and the recorder build their paths
// here, so dry-run and write mode cannot disagree.
func constructGoPath(kind constructKind, name, suffix string) string {
	return "internal/provider/" + string(kind) + "_" + constructFileStem(name) + suffix + ".go"
}

// constructTypeStem returns the part of a construct's Go identifiers that
// identifies it. They all are the stem between "", "New" or "Test" and a suffix
// for the kind ("Resource", "DataSource", "ActionModel" and so on), in the same
// package. The stem is the name in PascalCase, changed where different
// constructs would get the same identifier otherwise:
//
//   - "_" separates a word that starts with a digit: "pool_2" is not "pool2".
//   - "X" precedes what starts like "New" of another construct ("NewPool"),
//     what does not start with a letter, and what starts with such an X.
//   - For resources, "Impl" follows "List" and "Ephemeral": "IPListResource"
//     can only be the list resource of "IP". It also follows "Impl", so that
//     it can be taken off again.
//
// Like file names, the identifiers of a construct do not depend on the other
// constructs, so adding one never renames another.
func constructTypeStem(kind constructKind, name string) string {
	var b strings.Builder
	for i, word := range naming.SplitIdentifier(name) {
		r := []rune(word)
		if i > 0 && unicode.IsDigit(r[0]) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToUpper(r[0]))
		b.WriteString(string(r[1:]))
	}
	stem := b.String()
	if first, _ := utf8.DecodeRuneInString(stem); startsWithWord(stem, "New") || startsWithWord(stem, "X") || !unicode.IsLetter(first) {
		stem = "X" + stem
	}
	if kind == kindResourceFile {
		for _, suffix := range []string{"List", "Ephemeral", "Impl"} {
			if strings.HasSuffix(stem, suffix) {
				return stem + "Impl"
			}
		}
	}
	return stem
}

// startsWithWord reports whether stem has something else after word, and that
// is not the rest of a longer word.
func startsWithWord(stem, word string) bool {
	rest, ok := strings.CutPrefix(stem, word)
	return ok && rest != "" && (rest[0] < 'a' || rest[0] > 'z')
}
