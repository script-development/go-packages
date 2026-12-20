<?php

namespace App\Http\Requests;

use App\Rules\MaxBytes;
use App\Rules\Utf8;
use Illuminate\Foundation\Http\FormRequest;

class RosterRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'names' => ['sometimes', 'array'],
            'names.*' => ['string', new Utf8],
            'ids' => ['sometimes', 'nullable', 'array', 'max:3'],
            'ids.*' => ['integer', 'min:1'],
            'codes' => ['sometimes', 'array'],
            'codes.*' => ['bail', 'string', 'max:3', new MaxBytes(4)],
        ];
    }

    public function messages(): array
    {
        $messages = json_decode(file_get_contents(__DIR__.'/../../../../roster-messages.json'), true, 512, JSON_THROW_ON_ERROR);

        return array_column($messages, 1, 0);
    }
}
