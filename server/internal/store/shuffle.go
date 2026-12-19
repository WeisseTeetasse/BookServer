package store

import (
	"database/sql/driver"
	"fmt"

	"modernc.org/sqlite"
)

// shuffleFunc is the SQL function behind Sort "random": it turns a book id
// and a seed into a sort key. Each book's key depends on nothing but the two,
// so every page of a list agrees on the order, and adding or deleting a book
// leaves the others where they are.
const shuffleFunc = "shuffle_key"

func init() {
	sqlite.MustRegisterDeterministicScalarFunction(shuffleFunc, 2,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			id, ok1 := args[0].(int64)
			seed, ok2 := args[1].(int64)
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("%s: want two integers", shuffleFunc)
			}
			return shuffleKey(id, seed), nil
		})
}

func shuffleKey(id, seed int64) int64 {
	return int64(mix64(uint64(id) ^ mix64(uint64(seed))))
}

// mix64 is the SplitMix64 step: neighbouring inputs give unrelated outputs.
func mix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}
