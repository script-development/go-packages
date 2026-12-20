<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;
use Illuminate\Support\Facades\DB;

class LedgerCapRequest extends FormRequest
{
    protected function prepareForValidation(): void
    {
        if (! $this->isJson() && $this->input('entries') === [null]) {
            $this->merge(['entries' => []]);
        }
    }

    public function rules(): array
    {
        $count = DB::table('ledger_accounts')->count();
        $rules = [
            'label' => ['sometimes', 'string'],
            'entries' => ['nullable', 'array', 'max:'.$count],
            'note' => ['sometimes', 'string', 'max:3'],
        ];
        $entries = $this->input('entries');
        if (! (is_array($entries) && count($entries) > $count)) {
            $rules['entries.*.account'] = ['required', 'integer', 'exists:ledger_accounts,id'];
            $rules['label'][] = 'max:'.$count;
        }

        return $rules;
    }
}
