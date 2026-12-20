<?php

namespace App\Http\Requests;

use Illuminate\Foundation\Http\FormRequest;
use Illuminate\Validation\Rule;

class LedgerMemberRequest extends FormRequest
{
    public function rules(): array
    {
        return [
            'email' => ['sometimes', 'string', Rule::unique('ledger_members', 'email')->ignore($this->route('member'))],
        ];
    }
}
