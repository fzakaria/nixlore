package mail

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// The three directories of a Maildir. A message is written in tmp
	// and renamed into new, so a reader never sees half a message.
	maildirTmp = "tmp"
	maildirNew = "new"
	maildirCur = "cur"

	// The permissions of what the Maildir creates.
	maildirDirMode  = 0o755
	maildirFileMode = 0o644

	// fileNameSafe lists the characters of a Message-ID that are kept in
	// a file name besides letters and digits.
	fileNameSafe = "._@-"

	// fileNameFormat puts the date before the Message-ID, as seconds
	// padded to a width that sorts correctly until the year 2286.
	fileNameFormat = "%010d.%s"

	// fileNameReplacement stands in for every other character.
	fileNameReplacement = '_'
)

// Maildir is a directory that messages are delivered to. The importer
// reads the directory and removes what it has imported, so the Maildir is
// a queue between the converter and public-inbox, not an archive.
type Maildir struct {
	dir string
}

// OpenMaildir returns the Maildir at dir, creating it when it is missing.
func OpenMaildir(dir string) (*Maildir, error) {
	for _, sub := range []string{maildirTmp, maildirNew, maildirCur} {
		if err := os.MkdirAll(filepath.Join(dir, sub), maildirDirMode); err != nil {
			return nil, fmt.Errorf("open maildir: %w", err)
		}
	}
	return &Maildir{dir: dir}, nil
}

// Deliver writes the message into new/. The file is named after the date
// and the Message-ID. A message delivered twice before an import is one
// file, and an importer that reads the names in sorted order imports the
// messages in the order of their dates.
func (m *Maildir) Deliver(message Message, list List) error {
	name := fmt.Sprintf(fileNameFormat, message.Date.Unix(), fileName(message.ID))
	tmp := filepath.Join(m.dir, maildirTmp, name)
	if err := os.WriteFile(tmp, message.Render(list), maildirFileMode); err != nil {
		return fmt.Errorf("deliver %s: %w", message.ID, err)
	}
	if err := os.Rename(tmp, filepath.Join(m.dir, maildirNew, name)); err != nil {
		return fmt.Errorf("deliver %s: %w", message.ID, err)
	}
	return nil
}

// fileName turns a Message-ID into a file name: the angle brackets go, and
// a character that is not plainly safe in a file name is replaced.
func fileName(id string) string {
	inner := strings.TrimSuffix(strings.TrimPrefix(id, "<"), ">")
	return strings.Map(func(char rune) rune {
		isLetter := (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
		isDigit := char >= '0' && char <= '9'
		if isLetter || isDigit || strings.ContainsRune(fileNameSafe, char) {
			return char
		}
		return fileNameReplacement
	}, inner)
}
