<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class RemarkRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'contact' => ['required', 'string', 'max:20'],
            'title' => ['required', 'string', 'min:3', 'max:40'],
            'date' => ['sometimes', 'date', 'after:due'],
            'due' => ['sometimes', 'date'],
            'count' => ['sometimes', 'integer', 'min:1', 'max:9'],
            'kind' => ['sometimes', 'in:a,b'],
            'items' => ['sometimes', 'array'],
            'items.*.label' => ['required', 'string', 'max:8'],
            'code' => ['sometimes', 'string', 'max:3'],
            'note' => ['sometimes', 'string'],
            'memo' => ['sometimes', 'string'],
            'email' => ['sometimes', 'email', 'min:20'],
            'cc' => ['sometimes', 'email'],
        ];
    }

    public function messages(): array
    {
        $messages = json_decode(file_get_contents(__DIR__.'/../../../../messages-remarks.json'), true, 512, JSON_THROW_ON_ERROR);

        return array_column($messages, 1, 0);
    }
}
