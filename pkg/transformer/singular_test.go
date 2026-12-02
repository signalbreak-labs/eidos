package transformer

import "testing"

func TestSingularize_WordEndings(t *testing.T) {
	for plural, want := range map[string]string{
		// Already singular, or the same in both numbers.
		"status": "status", "dns": "dns", "news": "news", "kubernetes": "kubernetes",
		"analysis": "analysis", "campus": "campus", "access": "access", "series": "series",
		// -s
		"ids": "id", "apis": "api", "vms": "vm", "gpus": "gpu", "menus": "menu",
		"leases": "lease", "warehouses": "warehouse", "clauses": "clause", "archives": "archive",
		"services": "service", "photos": "photo", "shoes": "shoe", "sizes": "size",
		"databases": "database",
		// -ies
		"policies": "policy", "movies": "movie", "cookies": "cookie",
		// -es
		"branches": "branch", "caches": "cache", "heroes": "hero", "lenses": "lens",
		"viruses": "virus", "analyses": "analysis",
		// irregular
		"leaves": "leaf", "indices": "index", "quizzes": "quiz",
		// Only the last word of a name changes.
		"alert_policies": "alert_policy", "news_status": "news_status", "dns_records": "dns_record",
	} {
		if got := singularize(plural); got != want {
			t.Errorf("singularize(%q) = %q, want %q", plural, got, want)
		}
	}
}

func TestToSnakeCase_AcronymsKeepTheirSuffix(t *testing.T) {
	for in, want := range map[string]string{
		"userIDs": "user_ids", "APIs": "apis", "URLs": "urls", "IDsByName": "ids_by_name",
		"IPv4Address": "ipv4_address", "OAuth2Token": "oauth2_token", "myOAuthApp": "my_oauth_app",
		// A capital letter before other lower-case letters still starts a word.
		"HTTPServer": "http_server", "DBSize": "db_size", "isActive": "is_active",
	} {
		if got := ToSnakeCase(in); got != want {
			t.Errorf("ToSnakeCase(%q) = %q, want %q", in, got, want)
		}
	}
}
