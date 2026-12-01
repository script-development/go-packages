<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class CrateRequest extends FormRequest
{
    protected function prepareForValidation(): void
    {
        $this->merge(['crate' => $this->route('crate')]);
    }

    public function rules(): array
    {
        return [
            'crate' => ['required', 'integer', 'min:1'],
        ];
    }
}
