package acts

import (
	"context"

	"example.test/grove/internal/answers"
	"example.test/grove/internal/forms"
	"example.test/grove/internal/store"
)

type Upload struct{ db *store.DB }

func NewUpload(db *store.DB) *Upload { return &Upload{db: db} }

func (u *Upload) Execute(_ context.Context, _ forms.Upload) (answers.Receipt, error) {
	return answers.Receipt{}, nil
}

type Forget struct{}

func NewForget() Forget { return Forget{} }

func (Forget) Execute(_ context.Context, _ forms.Forget) error { return nil }
