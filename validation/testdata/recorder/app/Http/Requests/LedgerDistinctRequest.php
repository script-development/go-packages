<?php

namespace App\Http\Requests;

use App\Rules\LedgerDistinct;
use Illuminate\Foundation\Http\FormRequest;

class LedgerDistinctRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'entries' => ['bail', 'required', 'array', 'max:100', new LedgerDistinct],
            'entries.*.date' => ['required', 'string'],
            'entries.*.is_present' => ['required', 'boolean'],
        ];
    }
}
