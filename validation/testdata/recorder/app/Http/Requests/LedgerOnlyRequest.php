<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;

class LedgerOnlyRequest extends FormRequest
{
    public function rules(): array
    {
        $rules = [
            'ids' => ['nullable', 'array', 'max:100'],
            'picks' => ['sometimes', 'array'],
            'picks.*' => ['integer'],
        ];
        $ids = $this->input('ids');
        if (! (is_array($ids) && count($ids) > 100)) {
            $rules['ids.*'] = ['integer', 'numeric', 'exists:ledger_accounts,id'];
        }

        return $rules;
    }
}
