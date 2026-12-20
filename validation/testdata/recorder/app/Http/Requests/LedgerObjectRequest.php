<?php

namespace App\Http\Requests;

use App\Rules\Ledger\Exists;
use Illuminate\Foundation\Http\FormRequest;

class LedgerObjectRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'account' => ['sometimes', 'integer', new Exists],
        ];
    }
}
