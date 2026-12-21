<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class LedgerKeysRequest extends FormRequest
{
    public function rules(): array
    {
        return ['names' => ['required', 'array', 'max:100'], 'names.*' => ['string']];
    }
}
