<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class TrimFormRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'trimform' => ['required', 'array'],
            'trimform.*.text' => ['required', 'string'],
        ];
    }
}
