<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;
use Illuminate\Support\Facades\DB;

class LedgerIdsRequest extends FormRequest
{
    public function rules(): array
    {
        $count = DB::table('ledger_accounts')->count();
        $rules = [
            'ids' => ['nullable', 'array', 'max:'.$count],
            'ids.*' => ['integer'],
            'picks' => ['sometimes', 'array'],
            'picks.*' => ['integer', 'exists:ledger_accounts,id'],
        ];
        $ids = $this->input('ids');
        if (! (is_array($ids) && count($ids) > $count)) {
            $rules['ids.*'][] = 'exists:ledger_accounts,id';
        }

        return $rules;
    }
}
