package sdk

import "github.com/oapi-codegen/nullable"

// Nullable is a field the spec declares nullable. It has three states:
// unset, which leaves the field out of the request; null, which sends null
// (a PATCH uses it to clear the field); and a value. The zero value is
// unset. In a reply, IsSpecified, IsNull and Get tell them apart.
type Nullable[T any] = nullable.Nullable[T]

// Value returns a Nullable holding v.
func Value[T any](v T) Nullable[T] { return nullable.NewNullableWithValue(v) }

// Null returns a Nullable that sends null.
func Null[T any]() Nullable[T] { return nullable.NewNullNullable[T]() }
