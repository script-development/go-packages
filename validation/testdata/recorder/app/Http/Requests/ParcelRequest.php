<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class ParcelRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'title' => ['required', 'string', 'min:3', 'max:40'],
            'size' => ['required', 'in:small,large'],
            'count' => ['sometimes', 'integer', 'min:1', 'max:9'],
            'weight' => ['sometimes', 'numeric'],
            'tags' => ['sometimes', 'array', 'min:1', 'max:2'],
            'tags.*.label' => ['required', 'string', 'max:8'],
            'tags.*.count' => ['sometimes', 'integer', 'max:5'],
            'tags.*.code' => ['sometimes', 'string'],
            'sent_at' => ['sometimes', 'date'],
            'due_at' => ['sometimes', 'date', 'after:sent_at'],
        ];
    }
}
