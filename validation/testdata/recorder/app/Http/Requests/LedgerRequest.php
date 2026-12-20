<?php

namespace App\Http\Requests;

use App\Rules\LedgerSpan;
use Illuminate\Foundation\Http\FormRequest;
use Illuminate\Validation\Rule;

class LedgerRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'account' => ['sometimes', 'nullable', 'integer', 'exists:ledger_accounts,id'],
            'code' => ['sometimes', 'integer', 'max:5', 'exists:ledger_accounts,id'],
            'serial' => ['sometimes', 'integer', 'exists:ledger_accounts,id', 'max:2'],
            'bailed' => ['bail', 'sometimes', 'integer', 'exists:ledger_accounts,id', 'max:2'],
            'email' => ['sometimes', 'string', 'unique:ledger_members,email'],
            'alias' => ['sometimes', 'string', Rule::unique('ledger_members', 'email')->ignore(2)],
            'broken' => ['sometimes', 'integer', 'exists:ledger_nothing,id'],
            'entries' => ['sometimes', 'array'],
            'entries.*.account' => ['required', 'integer', 'exists:ledger_accounts,id', 'max:2'],
            'entries.*.closed' => ['sometimes', 'integer', new LedgerSpan],
        ];
    }

    public function messages(): array
    {
        $catalog = json_decode(file_get_contents(__DIR__.'/../../../../ledger-catalog.json'), true, 512, JSON_THROW_ON_ERROR);

        return array_column($catalog['messages'], 1, 0);
    }
}
