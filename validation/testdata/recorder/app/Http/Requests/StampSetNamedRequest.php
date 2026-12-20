<?php

namespace App\Http\Requests;

class StampSetNamedRequest extends StampSetRequest
{
    public function attributes(): array
    {
        return ['pool.*.code_id' => ':OTHER codes'];
    }
}
