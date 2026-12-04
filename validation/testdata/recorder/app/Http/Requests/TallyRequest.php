<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class TallyRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'code' => ['bail', 'required', 'string', 'max:5'],
            'note' => ['required', 'string', 'max:5'],
            'notches' => ['sometimes', 'array', 'min:1'],
            'notches.*.name' => ['bail', 'string', 'min:3'],
            'notches.*.qty' => ['sometimes', 'integer', 'max:5'],
            'size' => ['sometimes', 'integer', 'min:2', 'max:9', 'bail'],
        ];
    }
}
