// Package gallery is what SAND Gallery knows that the vault does not: which
// stored files are pictures, what order a timeline shows them in, which albums
// they have been put in, and where a new one is filed.
//
// None of it changes the vault. A picture stays in the folder it was stored
// in; the timeline is a reading of the index by date, and an album is a list
// of references kept in one small document, the Library, stored in the vault
// beside the pictures. The package does no I/O: the server reads the index
// and the document and hands them in.
package gallery
