package main

// The price catalog reads its providers' time zones, and a machine may
// have no zone database of its own: a minimal Linux, or Windows, which Go
// reads none of. The binary carries one.
import _ "time/tzdata"
