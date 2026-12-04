<?php

namespace App\Http\Requests;

use App\Rules\MaxBytes;
use App\Rules\Utf8;
use Illuminate\Foundation\Http\FormRequest;

class RuleRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'note' => ['required', 'string', new MaxBytes(8), 'max:6'],
            'title' => ['sometimes', 'string', 'max:6', new MaxBytes(8)],
            'text' => ['sometimes', 'string', new Utf8],
            'loose' => ['string', new Utf8],
            'memo' => ['sometimes', 'nullable', 'string', new Utf8],
            'password' => ['sometimes', 'string', new MaxBytes(1)],
            'code' => ['bail', 'sometimes', 'string', new MaxBytes(4), 'max:2'],
            'brief' => ['sometimes', 'string', new MaxBytes(2)],
            'blurb' => ['sometimes', 'string', new MaxBytes(2)],
            'blob' => ['sometimes', 'string', new Utf8],
            'phone' => ['sometimes', 'string', 'regex:/^[0-9 ]+$/'],
            'label' => ['sometimes', 'string', 'regex:/./u'],
            'current_password' => ['sometimes', 'string', 'regex:/^x$/'],
            'pair' => ['sometimes', 'string', 'regex:/^a,b$/'],
            'tag' => ['bail', 'sometimes', 'string', 'regex:/^[a-z]+$/', 'max:3'],
            'files' => ['sometimes', 'array'],
            'files.*.blob' => ['sometimes', 'string', new Utf8],
            'count' => ['sometimes', 'integer', new Utf8],
            'amount' => ['sometimes', 'numeric', new Utf8],
            'bag' => ['sometimes', 'array', new Utf8],
            'sizes' => ['sometimes', 'array'],
            'sizes.*.n' => ['sometimes', 'integer', new Utf8],
            'items' => ['sometimes', 'array'],
            'items.*.label' => ['required', 'string', new MaxBytes(3)],
        ];
    }

    public function messages(): array
    {
        $messages = json_decode(file_get_contents(__DIR__.'/../../../../app-rules-messages.json'), true, 512, JSON_THROW_ON_ERROR);

        return array_column($messages, 1, 0);
    }
}
