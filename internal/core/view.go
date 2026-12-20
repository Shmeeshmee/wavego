package core

// View is a saved view of the Overview: a filter query, a range and a bucket under a name (v2.0 SPEC §5).
type View struct{ Name, Query, Range, From, To, Bucket string }

// MaxViews is how many saved views the store keeps; SaveView refuses one more.
const MaxViews = 50
