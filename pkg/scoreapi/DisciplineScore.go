package scoreapi

type DisciplineScore struct {
	Discipline Discipline `json:"discipline"`
	Score      Score      `json:"score"`
}
