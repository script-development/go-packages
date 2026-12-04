<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class FlagRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'flag' => ['required', 'boolean'],
            'strict' => ['sometimes', 'boolean:strict'],
            'loose' => ['boolean'],
            'maybe' => ['nullable', 'boolean'],
        ];
    }
}
