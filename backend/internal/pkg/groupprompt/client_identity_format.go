package groupprompt

import (
	"regexp"
	"sort"
	"strings"
)

// Only dedicated identity delimiters select a region. Generic system, role,
// persona and instruction containers can also contain tools and are not selected.
var identitySectionNames = map[string]bool{
	"identity": true, "assistant_identity": true, "agent_identity": true,
	"client_identity": true, "model_identity": true,
	"assistant identity": true, "agent identity": true, "client identity": true,
	"model identity": true, "身份": true, "身份设定": true, "身份信息": true,
	"助手身份": true, "客户端身份": true, "模型身份": true, "角色身份": true,
}

var identityHeading = regexp.MustCompile(`^ {0,3}(#{1,6})[ \t]+(.+?)[ \t]*\r?$`)
var identityMarkup = regexp.MustCompile(`(?i)</?([a-z][a-z0-9_-]*)(?:\s+(?:[^"'<>]|"[^"]*"|'[^']*')*)?\s*/?>`)
var protectedIdentityHeading = regexp.MustCompile(`(?i)\b(?:tools?|examples?|commands?|terminal|workflow|instructions|constraints)\b|工具|示例|终端|操作|规则|约束|任务`)
var operationalIdentityText = regexp.MustCompile(`(?i)\b(?:tools?|functions?|exec|terminal|shell|bash|powershell|call_id|arguments|parameters|(?:read|write|edit|save|execute|run|invoke|call)_[a-z0-9_]+)\b|工具|终端|命令|参数|调用|脚本|工作区|文件`)

type identitySpan struct{ start, end int }
type identityElement struct {
	identitySpan
	name               string
	contentStart, stop int
}
type identityHeadingAt struct {
	identitySpan
	level int
	title string
}

func clientIdentityHeading(line string) (int, string) {
	match := identityHeading.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
	if match == nil {
		return 0, ""
	}
	title := strings.TrimSpace(match[2])
	if cut := strings.LastIndex(title, " #"); cut >= 0 && strings.Trim(title[cut+1:], "#") == "" {
		title = strings.TrimSpace(title[:cut])
	}
	return len(match[1]), strings.ToLower(title)
}

func stripClientIdentitySections(text string) string {
	protected, headings := identityProtectedStructure(text)
	elements := identityElements(text, protected)
	for i, heading := range headings {
		if !protectedIdentityHeading.MatchString(heading.title) {
			continue
		}
		end := len(text)
		for _, next := range headings[i+1:] {
			if next.level <= heading.level {
				end = next.start
				break
			}
		}
		protected = append(protected, identitySpan{heading.start, end})
	}
	for _, element := range elements {
		if protectedIdentityTag.MatchString(text[element.start:element.contentStart]) {
			protected = append(protected, element.identitySpan)
		}
	}
	var regions []identityElement
	for _, element := range elements {
		// Protected descendants are retained; an enclosing protected region
		// prevents treating a quoted/example identity as an active declaration.
		if !identitySectionNames[element.name] || identitySpanContains(protected, element.start) {
			continue
		}
		lineStart := strings.LastIndex(text[:element.start], "\n") + 1
		prefix := text[lineStart:element.start]
		if strings.Trim(prefix, " ") == "" && len(prefix) <= 3 {
			regions = append(regions, element)
		}
	}
	for i, heading := range headings {
		if !identitySectionNames[heading.title] || identitySpanContains(protected, heading.start) {
			continue
		}
		end := len(text)
		if i+1 < len(headings) {
			end = headings[i+1].start
		}
		regions = append(regions, identityElement{identitySpan: identitySpan{heading.start, end}, contentStart: heading.end, stop: end})
	}
	if len(regions) == 0 {
		return text
	}
	sort.Slice(regions, func(i, j int) bool {
		if regions[i].start == regions[j].start {
			return regions[i].end > regions[j].end
		}
		return regions[i].start < regions[j].start
	})
	var out strings.Builder
	position := 0
	for _, region := range regions {
		if region.start < position {
			continue
		}
		out.WriteString(text[position:region.start])
		out.WriteString(retainIdentityOperations(text, region, elements, protected, headings))
		position = region.end
	}
	out.WriteString(text[position:])
	return out.String()
}

func identityProtectedStructure(text string) ([]identitySpan, []identityHeadingAt) {
	var spans []identitySpan
	var headings []identityHeadingAt
	fence := ""
	for start, end := 0, 0; start < len(text); start = end {
		end = len(text)
		if n := strings.IndexByte(text[start:], '\n'); n >= 0 {
			end = start + n + 1
		}
		line := text[start:end]
		trimmed := strings.TrimSpace(line)
		var marker bool
		fence, marker = clientIdentityFence(line, fence)
		if marker || fence != "" || strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "\"") ||
			strings.HasPrefix(trimmed, "'") || strings.HasPrefix(trimmed, "`") ||
			strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			spans = append(spans, identitySpan{start, end})
			continue
		}
		if level, title := clientIdentityHeading(line); level > 0 {
			headings = append(headings, identityHeadingAt{identitySpan{start, end}, level, title})
		}
	}
	return spans, headings
}

func clientIdentityFence(line, current string) (string, bool) {
	line = strings.TrimSpace(line)
	if len(line) < 3 || (line[0] != '`' && line[0] != '~') {
		return current, false
	}
	n := 1
	for n < len(line) && line[n] == line[0] {
		n++
	}
	if n < 3 {
		return current, false
	}
	if current == "" {
		return line[:n], true
	}
	if current[0] == line[0] && n >= len(current) && strings.TrimSpace(line[n:]) == "" {
		return "", true
	}
	return current, false
}

func identityElements(text string, protected []identitySpan) []identityElement {
	var stack, elements []identityElement
	for _, match := range identityMarkup.FindAllStringSubmatchIndex(text, -1) {
		if identitySpanContains(protected, match[0]) {
			continue
		}
		name := strings.ToLower(text[match[2]:match[3]])
		raw := text[match[0]:match[1]]
		if strings.HasPrefix(raw, "</") {
			if len(stack) == 0 || stack[len(stack)-1].name != name {
				stack = nil
				continue
			}
			element := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			element.stop, element.end = match[0], match[1]
			elements = append(elements, element)
		} else if strings.HasSuffix(raw, "/>") {
			elements = append(elements, identityElement{identitySpan{match[0], match[1]}, name, match[1], match[1]})
		} else {
			stack = append(stack, identityElement{identitySpan{match[0], 0}, name, match[1], 0})
		}
	}
	return elements
}

func retainIdentityOperations(text string, region identityElement, elements []identityElement, protected []identitySpan, headings []identityHeadingAt) string {
	var keep []identitySpan
	for _, span := range protected {
		if span.start >= region.contentStart && span.end <= region.stop {
			keep = append(keep, span)
		}
	}
	for _, element := range elements {
		if element.start >= region.contentStart && element.end <= region.stop && !identitySectionNames[element.name] {
			keep = append(keep, element.identitySpan)
		}
	}
	for _, heading := range headings {
		if heading.start >= region.contentStart && heading.start < region.stop {
			keep = append(keep, identitySpan{heading.start, region.stop})
			break
		}
	}
	sort.Slice(keep, func(i, j int) bool { return keep[i].start < keep[j].start })
	var out strings.Builder
	position := region.contentStart
	plain := func(end int) {
		for _, line := range strings.SplitAfter(text[position:end], "\n") {
			if strings.TrimSpace(line) == "" || operationalIdentityText.MatchString(line) {
				out.WriteString(stripKnownClientIdentitySentences(line))
			} else if strings.HasSuffix(line, "\n") {
				out.WriteByte('\n')
			}
		}
		position = end
	}
	for _, span := range keep {
		if span.end <= position {
			continue
		}
		if span.start > position {
			plain(span.start)
		}
		out.WriteString(text[position:span.end])
		position = span.end
	}
	plain(region.stop)
	if strings.TrimSpace(out.String()) == "" {
		return ""
	}
	return out.String()
}

func identitySpanContains(spans []identitySpan, offset int) bool {
	for _, span := range spans {
		if span.start <= offset && offset < span.end {
			return true
		}
	}
	return false
}
