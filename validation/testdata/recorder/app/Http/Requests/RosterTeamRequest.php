<?php

namespace App\Http\Requests;

class RosterTeamRequest extends RosterRequest
{
    public function rules(): array
    {
        return [
            'teams' => ['sometimes', 'array'],
            'teams.*.name' => ['required', 'string'],
            'teams.*.days' => ['sometimes', 'array', 'max:7'],
            'teams.*.days.*' => ['integer', 'min:1', 'max:7'],
            'teams.*.slots' => ['sometimes', 'array'],
            'teams.*.slots.*.day' => ['bail', 'required', 'string', 'max:10'],
            'teams.*.slots.*.open' => ['required', 'boolean'],
        ];
    }
}
