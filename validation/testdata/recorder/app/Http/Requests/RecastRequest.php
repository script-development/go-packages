<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class RecastRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'shade' => ['required', 'string', 'in:a:VALUES,b'],
        ];
    }

    public function messages(): array
    {
        return ['shade.in' => 'Pick :values or :Values.'];
    }
}
