<?php

namespace App\Http\Requests;

trait PlainText
{
    public function rules(): array
    {
        return array_map(
            fn (array $rules) => in_array('string', $rules, true) ? [...$rules, 'not_regex:/[\p{C}\p{Zl}\p{Zp}]/u'] : $rules,
            parent::rules(),
        );
    }
}
