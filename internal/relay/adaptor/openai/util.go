package openai

import (
	"github.com/yeying-community/router/internal/relay/model"
)

func ErrorWrapper(err error, code string, statusCode int) *model.ErrorWithStatusCode {
	Error := model.Error{
		Message: err.Error(),
		Type:    "one_api_error",
		Code:    code,
	}
	return &model.ErrorWithStatusCode{
		RouterGenerated: true,
		Error:           Error,
		StatusCode:      statusCode,
	}
}
