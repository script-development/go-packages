<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class NeverTrimRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'password' => ['required', 'string', 'min:12', 'confirmed'],
            'current_password' => ['sometimes', 'string', 'min:12'],
            'label' => ['sometimes', 'string'],
            'items' => ['sometimes', 'array'],
            'items.*.password' => ['sometimes', 'string'],
        ];
    }
}
