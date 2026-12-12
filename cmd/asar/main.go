package main

import (
	"asar/internal/asar"
	"bufio"
	"fmt"
	"io"
	"os"

	"github.com/spf13/pflag"
)

var version = "v0.1.0"

const usage = `Usage: asar <command> [options]

Commands:
  pack|p <dir> <output>               Create an ASAR archive
  list|l <archive>                   List archive entries
  extract-file|ef <archive> <file>   Extract one file to the current directory
  extract|e <archive> <dest>          Extract the archive

Options:
  -h, --help       Show help
  -V, --version    Show version
`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "asar:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		_, err := fmt.Fprint(out, usage)
		return err
	}
	command := args[0]
	flags := pflag.NewFlagSet(command, pflag.ContinueOnError)
	flags.SetOutput(out)
	help := flags.BoolP("help", "h", false, "show command help")
	var opts asar.PackOptions
	var extractOpts asar.ExtractOptions
	var states bool
	var operands []string
	switch command {
	case "-h", "--help", "help":
		_, err := fmt.Fprint(out, usage)
		return err
	case "-V", "--version":
		_, err := fmt.Fprintln(out, version)
		return err
	case "pack", "p":
		command, operands = "pack", []string{"dir", "output"}
		flags.StringVar(&opts.Unpack, "unpack", "", "store matching files in the .unpacked directory")
		flags.StringVar(&opts.UnpackDir, "unpack-dir", "", "store matching directories in the .unpacked directory")
		flags.StringVar(&opts.Ordering, "ordering", "", "read file ordering from a text file")
		flags.BoolVar(&opts.ExcludeHidden, "exclude-hidden", false, "skip dotfiles and dot directories")
	case "list", "l":
		command, operands = "list", []string{"archive"}
		flags.BoolVarP(&states, "is-pack", "i", false, "show whether each entry is packed")
	case "extract-file", "ef":
		command, operands = "extract-file", []string{"archive", "file"}
		flags.BoolVar(&extractOpts.Verify, "verify", false, "verify file integrity before writing the extracted file")
	case "extract", "e":
		command, operands = "extract", []string{"archive", "dest"}
		flags.BoolVar(&extractOpts.Verify, "verify", false, "verify each file before writing the extracted file")
	default:
		return fmt.Errorf("unknown command %q (see asar --help)", command)
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *help {
		fmt.Fprintf(out, "Usage: asar %s [options]", command)
		for _, operand := range operands {
			fmt.Fprintf(out, " <%s>", operand)
		}
		fmt.Fprintln(out)
		flags.PrintDefaults()
		return nil
	}
	positional := flags.Args()
	if len(positional) < len(operands) {
		return fmt.Errorf("missing required argument %q", operands[len(positional)])
	}
	if len(positional) > len(operands) {
		return fmt.Errorf("unexpected argument %q", positional[len(operands)])
	}
	if command == "pack" {
		coverage, err := asar.Pack(positional[0], positional[1], opts)
		if err == nil && opts.Ordering != "" {
			_, err = fmt.Fprintf(out, "Ordering file has %g%% coverage.\n", coverage)
		}
		return err
	}
	archive, err := asar.Open(positional[0])
	if err != nil {
		return err
	}
	defer archive.Close()
	switch command {
	case "list":
		buffer := bufio.NewWriter(out)
		if err := archive.List(buffer, states); err != nil {
			return err
		}
		return buffer.Flush()
	case "extract-file":
		return archive.ExtractFile(positional[1], ".", extractOpts)
	default:
		return archive.Extract(positional[1], extractOpts)
	}
}
