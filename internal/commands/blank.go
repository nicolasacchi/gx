package commands

import (
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// listValue is a StringSlice flag that remembers a blank element: pflag drops
// it, so `--label a --label ""` would read as `--label a`.
type listValue struct {
	stringSlice
	blank bool
}

type stringSlice interface {
	pflag.Value
	pflag.SliceValue
}

func (v *listValue) Set(s string) error {
	before := len(v.GetSlice())
	if err := v.stringSlice.Set(s); err != nil {
		return err
	}
	after := v.GetSlice()
	v.blank = v.blank || len(after) == before || slices.ContainsFunc(after, isBlank)
	return nil
}

// listVar registers a repeatable, comma-separated flag. The command still has
// to name it in refuseEmptyFlags.
func listVar(cmd *cobra.Command, p *[]string, name, usage string) {
	cmd.Flags().StringSliceVar(p, name, nil, usage)
	f := cmd.Flags().Lookup(name)
	f.Value = &listValue{stringSlice: f.Value.(stringSlice)}
	f.DefValue = "" // pflag hides "[]" in the help only for its own types
}

func isBlank(s string) bool { return strings.TrimSpace(s) == "" }

// refuseEmptyFlags fails when one of the named flags was given a blank value,
// or a list with a blank element. gx would otherwise leave it out of the
// request, act on more than was asked and still report success.
func refuseEmptyFlags(cmd *cobra.Command, names ...string) error {
	for _, name := range names {
		f := cmd.Flag(name)
		if !f.Changed {
			continue
		}
		var blank bool
		switch v := f.Value.(type) {
		case *listValue:
			blank = v.blank
		case pflag.SliceValue:
			blank = slices.ContainsFunc(v.GetSlice(), isBlank)
		default:
			blank = isBlank(v.String())
		}
		if blank {
			return invalidInput("--%s has a blank value (an unset shell variable?): give a value or leave it out", name)
		}
	}
	return nil
}
