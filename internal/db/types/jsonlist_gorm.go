package types

// GormDataType tells gorm a JSONList is a plain text column. Without it gorm
// reads the slice type as a relation and refuses to parse any model holding
// one ("unsupported data type").
func (JSONList) GormDataType() string { return "text" }
