package acceptance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestTodoRoadmapIndexesEveryPlan(t *testing.T) {
	root := filepath.Join("..", "..", "TODO")
	indexData, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	index := string(indexData)
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}

	indexedPlans := make(map[string]int)
	linkPattern := regexp.MustCompile(`\]\(([a-z0-9-]+\.md)\)`)
	for _, match := range linkPattern.FindAllStringSubmatch(index, -1) {
		indexedPlans[match[1]]++
	}

	planCount := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || filepath.Ext(name) != ".md" || name == "README.md" {
			continue
		}
		planCount++
		if indexedPlans[name] != 1 {
			t.Errorf("%s appears %d times in TODO/README.md, want exactly once", name, indexedPlans[name])
		}
		data, readErr := os.ReadFile(filepath.Join(root, name))
		if readErr != nil {
			t.Error(readErr)
			continue
		}
		assertRoadmapPlanMetadata(t, name, string(data), index)
	}

	if len(indexedPlans) != planCount {
		t.Errorf("TODO/README.md indexes %d plan files, TODO contains %d", len(indexedPlans), planCount)
	}
	for name := range indexedPlans {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("TODO/README.md links missing plan %s: %v", name, err)
		}
	}
}

func assertRoadmapPlanMetadata(t *testing.T, name, plan, index string) {
	t.Helper()
	status := roadmapMetadata(plan, "Status")
	statusClass := ""
	for _, allowed := range []string{"proposed", "planned", "in progress", "blocked"} {
		if status == allowed || strings.HasPrefix(status, allowed+";") {
			statusClass = allowed
			break
		}
	}
	if statusClass == "" {
		t.Errorf("%s has unsupported status %q", name, status)
	}
	priority := roadmapMetadata(plan, "Priority")
	if priority != "HIGH" && priority != "MEDIUM" && priority != "LOW" {
		t.Errorf("%s has unsupported priority %q", name, priority)
	}

	rowPattern := regexp.MustCompile(`(?m)^\| \[[^]]+\]\(` + regexp.QuoteMeta(name) + `\) \| ([^|]+) \| ([^|]+) \|`)
	row := rowPattern.FindStringSubmatch(index)
	if row == nil {
		return
	}
	if indexed := strings.TrimSpace(row[1]); indexed != statusClass {
		t.Errorf("%s status is %q, index says %q", name, statusClass, indexed)
	}
	if indexed := strings.TrimSpace(row[2]); indexed != priority {
		t.Errorf("%s priority is %q, index says %q", name, priority, indexed)
	}

	for _, heading := range []string{
		"## Motivation", "## Scope", "## Non-goals", "## Proposed",
		"## Implementation phases", "## Verification strategy",
		"## Acceptance criteria", "## Risks", "## Unresolved decisions",
	} {
		if !strings.Contains(plan, heading) {
			t.Errorf("%s is missing required section beginning %q", name, heading)
		}
	}
}

func roadmapMetadata(plan, field string) string {
	prefix := field + ":"
	for _, line := range strings.Split(plan, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	return ""
}
