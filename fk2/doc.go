// Package fk2 implements profile FK/2 of FK-SPEC 2.0 (Fragmented Keys,
// version 2).
//
// FK/2 is a separate package from fragkeys on purpose. The FK/1 types in
// fragkeys carry tag versions as float64 and expose interfaces (CacheHandler,
// Tag) that external code implements; FK/2 versions are signed 64-bit
// integers with atomic storage operations, so retrofitting them would break
// the v0.1.0 API. Importing fk2 is the explicit profile switch; FK/1 users who
// never import it are unaffected, and the two profiles produce disjoint
// digests (the FK/2 composite string begins with "fk2:").
//
// Quick start:
//
//	fk2.Default.SetDefaultHandler(fk2.NewMemoryHandler("default"))
//	user, _ := fk2.NewStandardTag("user", "42")
//	key := fk2.NewKey("profile", user)
//	digest, err := key.Digest(ctx) // 32 lowercase hex characters
//	_, err = user.Increment(ctx)   // invalidates every key carrying the tag
//
// Redis storage lives in the fk2redis subpackage.
package fk2
