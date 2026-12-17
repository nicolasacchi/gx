package client

// OverrideEndpoints redirects the REST and GraphQL base URLs and returns a
// function that restores the originals. Intended for tests (in this and other
// packages) that point the client at an httptest server.
func OverrideEndpoints(rest, graphql string) func() {
	origRest, origGraphQL := baseURL, graphqlURL
	baseURL, graphqlURL = rest, graphql
	return func() { baseURL, graphqlURL = origRest, origGraphQL }
}

// OverrideUploadsEndpoint redirects the attachment upload host (normally
// https://uploads.github.com) and returns a function that restores it. Tests
// only: there is no flag or environment variable for it in the binary.
func OverrideUploadsEndpoint(uploads string) func() {
	orig := uploadsURL
	uploadsURL = uploads
	return func() { uploadsURL = orig }
}
