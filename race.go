//go:build race

package gpy

// raceFactor widens the outer memory limits of workers, because the race
// detector needs many times the memory of the program itself.
const raceFactor = 16
