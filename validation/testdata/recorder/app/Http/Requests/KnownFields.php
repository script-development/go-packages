<?php

namespace App\Http\Requests;

trait KnownFields
{
    public function rules(): array
    {
        $rules = parent::rules();
        foreach ($this->unknown($this->all(), []) as $path) {
            $rules[implode('.', array_map(fn ($key) => str_replace('.', '\.', (string) $key), $path))] = ['missing'];
        }

        return $rules;
    }

    private function unknown(array $data, array $path): array
    {
        $unknown = [];
        foreach ($data as $key => $value) {
            $at = [...$path, $key];
            if (! $this->matches($at, false)) {
                $unknown[] = $at;
            } elseif (is_array($value) && $this->matches($at, true)) {
                array_push($unknown, ...$this->unknown($value, $at));
            }
        }

        return $unknown;
    }

    private function matches(array $path, bool $within): bool
    {
        foreach (static::DECLARED as $declared) {
            $segments = explode('.', $declared);
            if (count($segments) < count($path) || ($within && count($segments) === count($path))) {
                continue;
            }
            foreach ($path as $i => $key) {
                if ($segments[$i] !== '*' && $segments[$i] !== (string) $key) {
                    continue 2;
                }
            }

            return true;
        }

        return false;
    }
}
