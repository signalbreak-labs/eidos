package generator

import "strings"

// fullAttrPath joins a parent attribute path with a child name. The empty parent
// path yields the child name alone, producing dotted paths such as
// "parent.child" as the generator descends through nested schemas.
func fullAttrPath(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "." + name
}

// elementPath returns the path of the elements of a collection.
func elementPath(path string) string {
	return path + collectionPathSuffix
}

// insideCollection reports whether path is in an element of a collection, where
// the framework does not allow dynamic attributes. They are allowed at the top
// level and in nested objects.
func insideCollection(path string) bool {
	return strings.Contains(path, elementPath(""))
}
