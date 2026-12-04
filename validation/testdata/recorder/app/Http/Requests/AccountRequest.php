<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class AccountRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'pin' => ['required', 'string', 'confirmed'],
            'code' => ['nullable', 'integer', 'confirmed'],
            'tag' => ['sometimes', 'string', 'confirmed:tag_repeat'],
            'keys' => ['sometimes', 'array'],
            'keys.*.secret' => ['required', 'string', 'confirmed'],
            'password' => ['sometimes', 'string', 'confirmed'],
        ];
    }
}
