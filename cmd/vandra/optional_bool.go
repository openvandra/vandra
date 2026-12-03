package main

import "strconv"

type optionalBool struct{ value *bool }

func (b *optionalBool) String() string {
	if b.value == nil {
		return "true"
	}
	return strconv.FormatBool(*b.value)
}
func (b *optionalBool) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	b.value = &v
	return nil
}
func (*optionalBool) IsBoolFlag() bool { return true }
