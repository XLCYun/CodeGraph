package contract

// Append transfers one validated graph into a distinct local ID namespace.
func (g *Graph) Append(prefix string, part *Graph) {
	id := func(old string) string {
		if old == "" {
			return ""
		}
		return prefix + old
	}
	for key, obj := range part.Objects {
		obj.ParentID = id(obj.ParentID)
		g.Objects[id(key)] = obj
	}
	for _, edge := range part.Relations {
		edge.SourceID = id(edge.SourceID)
		edge.TargetID = id(edge.TargetID)
		edge.ReceiverID = id(edge.ReceiverID)
		g.Relations = append(g.Relations, edge)
	}
	for _, issue := range part.Issues {
		issue.SourceID = id(issue.SourceID)
		g.Issues = append(g.Issues, issue)
	}
}
