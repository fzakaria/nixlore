package main

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// defaultRepository is the repository the archive is of.
	defaultRepository = "NixOS/nixpkgs"

	// defaultSpool is where fetched threads are kept.
	defaultSpool = "spool"

	// repositorySeparator sits between the owner and the name.
	repositorySeparator = "/"
)

// repository is the owner and name of a GitHub repository.
type repository struct {
	Owner string
	Name  string
}

// parseRepository reads "owner/name".
func parseRepository(text string) (repository, error) {
	owner, name, ok := strings.Cut(text, repositorySeparator)
	if !ok || owner == "" || name == "" || strings.Contains(name, repositorySeparator) {
		return repository{}, fmt.Errorf("repository %q is not of the form owner/name", text)
	}
	return repository{Owner: owner, Name: name}, nil
}

// parseNumbers reads thread numbers from the arguments of a command.
func parseNumbers(args []string) ([]int, error) {
	numbers := make([]int, 0, len(args))
	for _, arg := range args {
		number, err := strconv.Atoi(strings.TrimPrefix(arg, "#"))
		if err != nil || number <= 0 {
			return nil, fmt.Errorf("%q is not a thread number", arg)
		}
		numbers = append(numbers, number)
	}
	return numbers, nil
}
