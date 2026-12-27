// Package immich answers the Immich HTTP API from a photo library that is not
// Immich's, so that Immich's own clients can be pointed at SAND Vault.
//
// It is a translation and nothing else. What a library is — which files are
// pictures, where an upload goes, what an album is — is behind the Library
// interface (library.go), and who may ask is behind Sessions (auth.go); this
// package only speaks the wire protocol on top of them. It knows nothing of
// the vault, and its tests run against a library held in memory.
//
// The protocol is Immich's as of APIVersion, read from its OpenAPI document.
// Only the part a client needs to show a timeline, open a picture, keep
// albums and upload is here. Everything Immich does that SAND Vault does not
// — faces, search, maps, sharing, a trash, more than one user — is reported
// as turned off where the protocol has a way to say so, answered empty where
// a client asks anyway, and refused in words where it would be a change that
// did not happen.
package immich

// APIVersion is the Immich release whose API this package speaks. A client
// built for another may ask for things that are not here.
const APIVersion = "4.0.0"
