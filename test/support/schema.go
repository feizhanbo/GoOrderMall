// Package support contains test-only infrastructure helpers.
package support

import (
	"bufio"
	"fmt"
	"strings"
)

// DesignStatements accepts only the CREATE TABLE/TRIGGER blocks of design §23.
// A delimiter terminates a statement only at the end of a line; trigger bodies
// use the explicit $$ delimiter. The initialization database block is excluded.
func DesignStatements(document string) ([]string, error) {
	start := strings.Index(document, "### 23.2 ")
	end := strings.Index(document, "## 24.")
	if start < 0 || end <= start {
		return nil, fmt.Errorf("missing design section 23")
	}
	scanner := bufio.NewScanner(strings.NewReader(document[start:end]))
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	inSQL := false
	delimiter := ";"
	var pending strings.Builder
	var statements []string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "```") {
			if inSQL && strings.TrimSpace(pending.String()) != "" {
				return nil, fmt.Errorf("unterminated SQL block")
			}
			inSQL = line == "```sql" || line == "``` sql"
			continue
		}
		if !inSQL || line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		if strings.HasPrefix(line, "DELIMITER ") {
			if pending.Len() != 0 {
				return nil, fmt.Errorf("delimiter inside statement")
			}
			delimiter = strings.TrimSpace(strings.TrimPrefix(line, "DELIMITER "))
			if delimiter != ";" && delimiter != "$$" {
				return nil, fmt.Errorf("unsupported delimiter")
			}
			continue
		}
		pending.WriteString(line)
		pending.WriteByte('\n')
		if strings.HasSuffix(line, delimiter) {
			s := strings.TrimSpace(pending.String())
			s = strings.TrimSpace(strings.TrimSuffix(s, delimiter))
			if !strings.HasPrefix(s, "CREATE TABLE ") && !strings.HasPrefix(s, "CREATE TRIGGER ") {
				return nil, fmt.Errorf("unexpected schema statement")
			}
			statements = append(statements, s)
			pending.Reset()
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if pending.Len() != 0 || len(statements) == 0 {
		return nil, fmt.Errorf("incomplete schema")
	}
	return statements, nil
}
